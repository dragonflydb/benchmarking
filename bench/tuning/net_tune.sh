#!/bin/bash

# Source of truth: bakery/ubuntu-dev/provision/files/net_tune.sh
# This is an embedded copy consumed by bench/tuning/tuning.go. Keep the two in
# sync; changes to the tuning logic should land in the bakery original first.

set -e

# ec2 for aws, gce for google, azure for azure
PLATFORM=$(cloud-init query platform)
VCPUS=$(grep -c ^processor /proc/cpuinfo)

# Hyper threading enabled
SMT_ACTIVE=$(cat /sys/devices/system/cpu/smt/active)

echo "Platform: $PLATFORM CPU: $VCPUS SMT: $SMT_ACTIVE"

# Get the physical interface name
IFACE=$(ls -l /sys/class/net/ | grep -v virtual | tail -1 | awk -F'/' '{print $NF}')

# Test it's working
ip addr show $IFACE

# Combined queues supported by the NIC
MAX_Q=$(ethtool -l $IFACE | grep -m1 Combined | awk '{print $2}')

if (( SMT_ACTIVE == 1 )) && [[ "$PLATFORM" == "ec2" ]]; then
  # Decrease number of queues if SMT is active and number of queue is greater than number
  # of physical cores.
  # Check of MAX_Q is a number, on some platforms it's n/a.
  if expr "$MAX_Q" + 0 &>/dev/null; then
    if (( VCPUS <= MAX_Q )); then
        ethtool -L $IFACE combined $(( VCPUS / 2 ))
    fi
  fi
fi

NIC_DRIVER=$(ethtool -i $IFACE | grep driver | awk '{print $2}')

if [[ $NIC_DRIVER == "virtio_net" ]]; then
    INT_DEV="virtio1-input"
    TX_IRQS=($(cat /proc/interrupts | grep virtio1-output | awk -F':' '{print $1}' | tr -d ' '))
elif  [[ $NIC_DRIVER == "gve" ]]; then   # GCP
    INT_DEV=gve-ntfy-blk
elif  [[ $NIC_DRIVER == "hv_netvsc" ]]; then  # Azure
    INT_DEV=mlx5_comp
else
    INT_DEV=$IFACE
fi

# Get the IRQs for the ethernet device
IRQS=($(cat /proc/interrupts | grep $INT_DEV | awk -F':' '{print $1}' | tr -d ' '))
NUM_IRQS=${#IRQS[@]}
NUM_TX_IRQS=${#TX_IRQS[@]}
NUM_RX_QUEUES=$(ls -1d /sys/class/net/$IFACE/queues/rx-* | wc -l)

# We map each queue to one or more CPUs by mapping a stride of CPUs to each queue.
CPUS_PER_QUEUE=$(( VCPUS / NUM_RX_QUEUES ))   # Number of CPUs in a stride
CPU_DELTA=$(( VCPUS / CPUS_PER_QUEUE ))  # Stride of CPUs per queue
echo "RX_QUEUES: $NUM_RX_QUEUES CPUS_PER_QUEUE: $CPUS_PER_QUEUE CPU_DELTA: $CPU_DELTA"

mask_chain() {
    local chunks=("$@")

    # Join chunks in reverse order and print in hexadecimal format
    local joined_mask=""
    for (( i=$((${#chunks[@]} - 1)); i > 0; i-- )); do
        joined_mask+=$(printf "%08x," "${chunks[$i]}")
    done
    joined_mask+=$(printf "%08x" "${chunks[0]}")

    # Print the joined mask
    echo "$joined_mask"
}

queue_mask()
{
    local cpuid=$1
    local count=$2
    local delta=$3
    local mask=0
    local index=0
    local chunks=()

    for (( i=index; i<count; i++ ))
    do
        if (( cpuid >= 32 )); then
            cpuid=$((cpuid - 32))
            chunks+=($mask)
            mask=0
        fi

        mask=$((mask | (1 << cpuid)))
        cpuid=$((cpuid + delta))
    done
    if (( mask > 0 )); then
        chunks+=($mask)
    fi
    mask_chain "${chunks[@]}"
}

setup_queues()
{
    local IFACE=$1
    local que_prefix="/sys/class/net/$IFACE/queues"
    local q_count=$(ls -1 $que_prefix/*/xps_cpus | wc -l)
    local start_cpuid=0
    local cpus_per_q=$CPUS_PER_QUEUE
    local cpus_delta=$CPU_DELTA

    # If we have much more CPUs than queues, we switch to having dedicated CPUS
    # for IRQs and io threads. The assumption is that dragonfly runs with --conn_use_incoming_cpu
    # and the same CPUs that handle IRQs also handle the connections. We use twice more cpus than 
    # #IRQS for handling the connections and IRQs.
    # In addition, we assume that dragonfly limits num_shards to
    # $((VCPUS - 2 * NUM_RX_QUEUES)), so that the last 2 * NUM_RX_QUEUES CPUs are used
    # only for networking I/O.
    
    if (( CPUS_PER_QUEUE > 2 )); then
        # According to https://docs.kernel.org/networking/scaling.html#rps-configuration
        # We configure RPS to be the same CPU as RSS.
        # 2 CPUS per queue.
        start_cpuid=$((VCPUS - 2 * NUM_RX_QUEUES))  
        cpus_per_q=2
        cpus_delta=$NUM_RX_QUEUES
    fi

    for (( i=0; i<$q_count; i++ ))
    do
        local MASK=$(queue_mask $start_cpuid $cpus_per_q $cpus_delta)
        echo "Setting RPS/XPS for $IFACE queue $i to CPU $start_cpuid (mask $MASK)"
        echo $MASK > $que_prefix/tx-$i/xps_cpus
        echo $MASK > $que_prefix/rx-$i/rps_cpus
        start_cpuid=$((start_cpuid + 1))
    done
}

set_irqs()
{
    local IFACE=$1
    shift
    local cpuid=$1
    shift
    local IRQ_ARR=("$@")  # Capture the remaining arguments as an array
    
    local irqargs=""
    local num_irqs=${#IRQ_ARR[@]}
    echo "Number of irqs: $num_irqs, number of CPUs: $VCPUS"

    for irq in ${IRQ_ARR[*]}
    do
        echo $cpuid > /proc/irq/$irq/smp_affinity_list
        echo "Setting IRQ $irq to CPU $cpuid"
        cpuid=$(( (cpuid+1) % VCPUS ))
        irqargs="$irqargs --banirq=$irq "
    done
    # we do not append because subsequent restarts will just add more lines.
    echo "IRQBALANCE_ARGS=$irqargs" > /etc/default/irqbalance
}

# If we have much more CPUs than RX queues, we assign the last CPUs to the RX queues.
if (( CPUS_PER_QUEUE > 2 )); then
    cpustart=$((VCPUS - NUM_RX_QUEUES))
    set_irqs  $IFACE $cpustart "${IRQS[@]}"
else        
    set_irqs  $IFACE 0 "${IRQS[@]}"
fi

if (( NUM_TX_IRQS > 0 )); then
    echo "Setting TX IRQs for $IFACE"
    set_irqs $IFACE 0 "${TX_IRQS[@]}"
fi

# Steer IRQs to CPUs if we have more CPUs than IRQs
if (( VCPUS > NUM_RX_QUEUES)); then
    setup_queues $IFACE
fi

systemctl restart irqbalance || true

echo "Attempting to enable adaptive-rx" 
ethtool -C $IFACE adaptive-rx on || true

echo "Tuned network settings"
