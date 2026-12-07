#!/bin/bash
# Launch, run, fetch, and terminate the benchmark instance from a laptop.
# Requires the AWS CLI v2 signed in to your account, plus ssh, rsync, and curl.
#
#   PROFILE=full (c7g.8xlarge, default) or PROFILE=c7g4x (c7g.4xlarge, directional)
#   ./ec2.sh up      # key pair, security group (SSH from this IP only), instance
#   ./ec2.sh push    # copy the harness to the instance
#   ./ec2.sh run     # start run_all.sh under nohup (about 2.5 hours, including Dragonfly v2.1.0)
#   ./ec2.sh status  # tail the run log
#   ./ec2.sh fetch   # copy results/ back
#   ./ec2.sh down    # terminate the instance, delete the key pair and group
set -euo pipefail
cd "$(dirname "$0")"
# Optional settings (AWS_PROFILE, REGION, PROFILE) from .env; see .env.example.
if [ -f .env ]; then
  while IFS='=' read -r k v; do
    case "$k" in ''|\#*) continue ;; esac
    [ -z "${!k+x}" ] && export "$k=$v"   # command-line values win over .env
  done < .env
fi
[ -z "${AWS_PROFILE:-}" ] && unset AWS_PROFILE
REGION="${REGION:-${AWS_REGION:-us-east-1}}"
PROFILE="${PROFILE:-full}"
case "$PROFILE" in
  full)  TYPE="c7g.8xlarge"; RES=results ;;
  c7g4x) TYPE="c7g.4xlarge"; RES=results-c7g4x ;;
  c7g4x-w16) TYPE="c7g.4xlarge"; RES=results-c7g4x-w16 ;;
  *) echo "unknown PROFILE $PROFILE"; exit 1 ;;
esac
NAME="llamaindex-dfly-bench"
STATE=".ec2-state"
AWS="aws --region $REGION"

ssh_cmd() { ssh -o StrictHostKeyChecking=accept-new -i "$NAME.pem" "ubuntu@$(cat $STATE/ip)" "$@"; }

case "${1:-}" in
up)
  mkdir -p $STATE
  AMI=$($AWS ssm get-parameters --names \
    /aws/service/canonical/ubuntu/server/24.04/stable/current/arm64/hvm/ebs-gp3/ami-id \
    --query 'Parameters[0].Value' --output text)
  $AWS ec2 create-key-pair --key-name $NAME --query KeyMaterial --output text > $NAME.pem
  chmod 600 $NAME.pem
  MYIP=$(curl -s https://checkip.amazonaws.com)
  SG=$($AWS ec2 create-security-group --group-name $NAME --description "$NAME ssh" \
    --query GroupId --output text)
  $AWS ec2 authorize-security-group-ingress --group-id $SG --protocol tcp --port 22 --cidr "$MYIP/32"
  ID=$($AWS ec2 run-instances --image-id $AMI --instance-type $TYPE --key-name $NAME \
    --security-group-ids $SG \
    --block-device-mappings 'DeviceName=/dev/sda1,Ebs={VolumeSize=40,VolumeType=gp3}' \
    --instance-initiated-shutdown-behavior terminate \
    --tag-specifications "ResourceType=instance,Tags=[{Key=Name,Value=$NAME}]" \
    --query 'Instances[0].InstanceId' --output text)
  echo $SG > $STATE/sg; echo $ID > $STATE/id
  $AWS ec2 wait instance-running --instance-ids $ID
  $AWS ec2 describe-instances --instance-ids $ID \
    --query 'Reservations[0].Instances[0].PublicIpAddress' --output text > $STATE/ip
  echo "instance $ID at $(cat $STATE/ip)" ;;
push)
  rsync -az -e "ssh -i $NAME.pem -o StrictHostKeyChecking=accept-new" \
    --exclude data --exclude .venv --exclude "results*" \
    --exclude "$STATE" --exclude "*.pem" ./ "ubuntu@$(cat $STATE/ip):bench/" ;;
run)
  # Safety net: the instance terminates itself after 12 hours whatever happens.
  ssh_cmd "sudo shutdown -h +720 >/dev/null 2>&1; cd bench && PROFILE=$PROFILE nohup ./run_all.sh > run_all.out 2>&1 < /dev/null &" ;;
status)
  ssh_cmd 'tail -n 20 bench/run_all.out' ;;
fetch)
  for d in "$RES" "$RES-v21"; do
    mkdir -p "$d"
    rsync -az -e "ssh -i $NAME.pem" "ubuntu@$(cat $STATE/ip):bench/$d/" "$d/"
  done
  rsync -az -e "ssh -i $NAME.pem" "ubuntu@$(cat $STATE/ip):bench/run_all.out" "$RES/" ;;
down)
  $AWS ec2 terminate-instances --instance-ids "$(cat $STATE/id)" >/dev/null
  $AWS ec2 wait instance-terminated --instance-ids "$(cat $STATE/id)"
  $AWS ec2 delete-security-group --group-id "$(cat $STATE/sg)"
  $AWS ec2 delete-key-pair --key-name $NAME
  rm -rf $STATE $NAME.pem
  echo terminated ;;
*) sed -n '2,12p' "$0"; exit 1 ;;
esac
