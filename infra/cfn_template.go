package infra

import (
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"
)

// TemplateParams are the inputs to RenderTemplate.
type TemplateParams struct {
	RunID            string
	ServerInstance   string
	ClientInstance   string
	ServerArch       string
	ClientArch       string
	AvailabilityZone string
	SSHPublicKey     string

	// UbuntuVersion selects the Ubuntu release for all instances, e.g.
	// "22.04" or "24.04". Empty defaults to 22.04. Newer releases ship a
	// newer glibc, which some Dragonfly builds need.
	UbuntuVersion string

	// Replicas provisions N extra instances in the same subnet, SG and
	// placement group. Zero renders the same template it did before
	// replicas were a thing.
	Replicas        int
	ReplicaInstance string
	ReplicaArch     string
}

// defaultUbuntuVersion is used when TemplateParams.UbuntuVersion is empty.
const defaultUbuntuVersion = "22.04"

// ubuntuVolumeType returns the EBS volume type Canonical files its SSM AMI
// parameters under for a given Ubuntu release: gp3 for 23.10 and newer, gp2
// for the older LTS releases.
func ubuntuVolumeType(version string) string {
	switch version {
	case "23.10", "24.04", "24.10", "25.04", "25.10", "26.04":
		return "ebs-gp3"
	default: // 20.04, 22.04, ...
		return "ebs-gp2"
	}
}

// ssmPathForArch returns Canonical's public SSM parameter for the latest
// Ubuntu AMI of the given release and architecture. CloudFormation resolves
// it to an AMI ID when the stack is created.
func ssmPathForArch(arch, version string) string {
	if version == "" {
		version = defaultUbuntuVersion
	}
	suffix := "amd64"
	if arch == "arm64" {
		suffix = "arm64"
	}
	return fmt.Sprintf("/aws/service/canonical/ubuntu/server/%s/stable/current/%s/hvm/%s/ami-id",
		version, suffix, ubuntuVolumeType(version))
}

// RenderTemplate returns the CloudFormation YAML for a single run: VPC,
// networking, security group, placement group, key pair and EC2 instances.
// It's deterministic, so the same inputs always produce byte-identical
// YAML.
func RenderTemplate(p TemplateParams) (string, error) {
	if p.RunID == "" {
		return "", fmt.Errorf("RunID is required")
	}
	if p.ServerArch == "" || p.ClientArch == "" {
		return "", fmt.Errorf("ServerArch and ClientArch are required")
	}
	if p.ServerInstance == "" || p.ClientInstance == "" {
		return "", fmt.Errorf("ServerInstance and ClientInstance are required")
	}
	if strings.TrimSpace(p.SSHPublicKey) == "" {
		return "", fmt.Errorf("SSHPublicKey is required")
	}
	if p.Replicas < 0 {
		return "", fmt.Errorf("Replicas must be >= 0")
	}
	if p.Replicas > 0 {
		if p.ReplicaInstance == "" || p.ReplicaArch == "" {
			return "", fmt.Errorf("ReplicaInstance and ReplicaArch are required when Replicas > 0")
		}
	}

	keyName := fmt.Sprintf("dfbench-key-%s", p.RunID)

	tmpl := yaml.MapSlice{
		item("AWSTemplateFormatVersion", "2010-09-09"),
		item("Description", fmt.Sprintf("dfbench run %s - isolated VPC with server + client EC2 instances in a cluster placement group for benchmarking.", p.RunID)),
		item("Parameters", buildParameters(p)),
		item("Resources", buildResources(p, keyName)),
		item("Outputs", buildOutputs(p)),
	}

	data, err := yaml.Marshal(tmpl)
	if err != nil {
		return "", fmt.Errorf("marshal template: %w", err)
	}
	return string(data), nil
}

func buildResources(p TemplateParams, keyName string) yaml.MapSlice {
	// Shared tags plus a resource-specific Name.
	dfbenchTagsFor := func(name string) []yaml.MapSlice {
		return []yaml.MapSlice{
			tag("Name", name),
			tag(dfbenchTagKey, dfbenchTagValue),
			tag("dfbench-run", p.RunID),
		}
	}

	subnetProps := yaml.MapSlice{
		item("VpcId", ref("VPC")),
		item("CidrBlock", "10.0.1.0/24"),
	}
	if p.AvailabilityZone != "" {
		subnetProps = append(subnetProps, item("AvailabilityZone", p.AvailabilityZone))
	}
	subnetProps = append(subnetProps,
		item("MapPublicIpOnLaunch", true),
		item("Tags", dfbenchTagsFor(fmt.Sprintf("dfbench-%s-subnet", p.RunID))),
	)

	resources := yaml.MapSlice{
		item("VPC", resource("AWS::EC2::VPC", nil, yaml.MapSlice{
			item("CidrBlock", "10.0.0.0/16"),
			item("EnableDnsSupport", true),
			item("EnableDnsHostnames", true),
			item("Tags", dfbenchTagsFor(fmt.Sprintf("dfbench-%s-vpc", p.RunID))),
		})),

		item("IGW", resource("AWS::EC2::InternetGateway", nil, yaml.MapSlice{
			item("Tags", dfbenchTagsFor(fmt.Sprintf("dfbench-%s-igw", p.RunID))),
		})),

		item("IGWAttachment", resource("AWS::EC2::VPCGatewayAttachment", nil, yaml.MapSlice{
			item("VpcId", ref("VPC")),
			item("InternetGatewayId", ref("IGW")),
		})),

		item("Subnet", resource("AWS::EC2::Subnet", nil, subnetProps)),

		item("RouteTable", resource("AWS::EC2::RouteTable", nil, yaml.MapSlice{
			item("VpcId", ref("VPC")),
			item("Tags", dfbenchTagsFor(fmt.Sprintf("dfbench-%s-rt", p.RunID))),
		})),

		// The route can't target the IGW until it's attached.
		item("DefaultRoute", resource("AWS::EC2::Route", "IGWAttachment", yaml.MapSlice{
			item("RouteTableId", ref("RouteTable")),
			item("DestinationCidrBlock", "0.0.0.0/0"),
			item("GatewayId", ref("IGW")),
		})),

		item("SubnetRouteTableAssoc", resource("AWS::EC2::SubnetRouteTableAssociation", nil, yaml.MapSlice{
			item("SubnetId", ref("Subnet")),
			item("RouteTableId", ref("RouteTable")),
		})),

		// The self-referencing ingress rule lives in a separate resource
		// below; inlining it would be a circular dependency.
		item("SecurityGroup", resource("AWS::EC2::SecurityGroup", nil, yaml.MapSlice{
			item("GroupDescription", "dfbench security group - allows SSH and intra-group traffic"),
			item("VpcId", ref("VPC")),
			item("SecurityGroupIngress", []yaml.MapSlice{
				{
					item("IpProtocol", "tcp"),
					item("FromPort", 22),
					item("ToPort", 22),
					item("CidrIp", "0.0.0.0/0"),
					item("Description", "SSH from anywhere (for dfbench orchestration)"),
				},
			}),
			item("Tags", dfbenchTagsFor(fmt.Sprintf("dfbench-%s-sg", p.RunID))),
		})),

		// Let the client reach the server on any port without opening it
		// to the public.
		item("IntraGroupIngress", resource("AWS::EC2::SecurityGroupIngress", nil, yaml.MapSlice{
			item("GroupId", ref("SecurityGroup")),
			item("IpProtocol", "-1"),
			item("SourceSecurityGroupId", ref("SecurityGroup")),
			item("Description", "Allow all traffic between members of this SG"),
		})),

		// Cluster placement keeps the instances on one rack for low,
		// consistent RTT.
		item("PlacementGroup", resource("AWS::EC2::PlacementGroup", nil, yaml.MapSlice{
			item("Strategy", "cluster"),
		})),

		// Only the public key gets uploaded; the private key stays local.
		item("KeyPair", resource("AWS::EC2::KeyPair", nil, yaml.MapSlice{
			item("KeyName", keyName),
			item("PublicKeyMaterial", strings.TrimSpace(p.SSHPublicKey)),
			item("Tags", dfbenchTagsFor(keyName)),
		})),

		item("ServerInstance", instanceResource(p.RunID, "server", "ServerAMI", p.ServerInstance)),
		item("ClientInstance", instanceResource(p.RunID, "client", "ClientAMI", p.ClientInstance)),
	}

	// All replicas share one ReplicaAMI parameter since they use the same
	// architecture.
	for i := 0; i < p.Replicas; i++ {
		logicalID := fmt.Sprintf("ReplicaInstance%d", i)
		roleTag := fmt.Sprintf("replica-%d", i)
		resources = append(resources,
			item(logicalID, instanceResource(p.RunID, roleTag, "ReplicaAMI", p.ReplicaInstance)),
		)
	}

	return resources
}

// buildParameters emits the Parameters block. The AMI parameters are SSM
// paths CloudFormation resolves at stack-create time; Provision overrides
// the defaults per architecture.
func buildParameters(p TemplateParams) yaml.MapSlice {
	amiParam := func(defaultPath string) yaml.MapSlice {
		return yaml.MapSlice{
			item("Type", "AWS::SSM::Parameter::Value<AWS::EC2::Image::Id>"),
			item("Default", defaultPath),
			item("Description", "SSM parameter path whose value is the AMI ID to launch (resolved at stack-create time)."),
		}
	}
	params := yaml.MapSlice{
		item("ServerAMI", amiParam(ssmPathForArch(p.ServerArch, p.UbuntuVersion))),
		item("ClientAMI", amiParam(ssmPathForArch(p.ClientArch, p.UbuntuVersion))),
	}
	// Only emit ReplicaAMI when replicas are requested, so replica-free
	// templates stay unchanged.
	if p.Replicas > 0 {
		params = append(params, item("ReplicaAMI", amiParam(ssmPathForArch(p.ReplicaArch, p.UbuntuVersion))))
	}
	return params
}

// instanceResource renders a single EC2 instance. amiParam is the logical
// name of the template parameter holding the AMI ID.
func instanceResource(runID, role, amiParam, instanceType string) yaml.MapSlice {
	tags := []yaml.MapSlice{
		tag("Name", fmt.Sprintf("dfbench-%s-%s", role, runID)),
		tag(dfbenchTagKey, dfbenchTagValue),
		tag("dfbench-run", runID),
		tag("dfbench-role", role),
	}
	// Ref on a placement group returns its name, which is exactly what
	// PlacementGroupName wants.
	return resource("AWS::EC2::Instance", nil, yaml.MapSlice{
		item("ImageId", ref(amiParam)),
		item("InstanceType", instanceType),
		item("KeyName", ref("KeyPair")),
		item("PlacementGroupName", ref("PlacementGroup")),
		item("NetworkInterfaces", []yaml.MapSlice{
			{
				item("AssociatePublicIpAddress", true),
				item("DeviceIndex", 0),
				item("SubnetId", ref("Subnet")),
				item("GroupSet", []any{ref("SecurityGroup")}),
			},
		}),
		item("Tags", tags),
	})
}

// buildOutputs exposes the public and private IPs of every instance.
func buildOutputs(p TemplateParams) yaml.MapSlice {
	output := func(desc string, value yaml.MapSlice) yaml.MapSlice {
		return yaml.MapSlice{
			item("Description", desc),
			item("Value", value),
		}
	}
	outputs := yaml.MapSlice{
		item("ServerPublicIP", output("Public IP of the server instance (for SSH from dfbench)", getAtt("ServerInstance", "PublicIp"))),
		item("ServerPrivateIP", output("Private IP of the server instance (for memtier client)", getAtt("ServerInstance", "PrivateIp"))),
		item("ClientPublicIP", output("Public IP of the client instance (for SSH from dfbench)", getAtt("ClientInstance", "PublicIp"))),
		item("ClientPrivateIP", output("Private IP of the client instance", getAtt("ClientInstance", "PrivateIp"))),
	}
	for i := 0; i < p.Replicas; i++ {
		logicalID := fmt.Sprintf("ReplicaInstance%d", i)
		pubKey := fmt.Sprintf("Replica%dPublicIP", i)
		privKey := fmt.Sprintf("Replica%dPrivateIP", i)
		outputs = append(outputs,
			item(pubKey, output(fmt.Sprintf("Public IP of replica %d (for SSH from dfbench)", i), getAtt(logicalID, "PublicIp"))),
			item(privKey, output(fmt.Sprintf("Private IP of replica %d (for master replication connection)", i), getAtt(logicalID, "PrivateIp"))),
		)
	}
	return outputs
}

// resource builds a CloudFormation resource declaration. dependsOn may be
// nil, a string, or a []string.
func resource(typ string, dependsOn any, props yaml.MapSlice) yaml.MapSlice {
	out := yaml.MapSlice{item("Type", typ)}
	if dependsOn != nil {
		out = append(out, item("DependsOn", dependsOn))
	}
	out = append(out, item("Properties", props))
	return out
}

func item(k string, v any) yaml.MapItem {
	return yaml.MapItem{Key: k, Value: v}
}

func ref(name string) yaml.MapSlice {
	return yaml.MapSlice{item("Ref", name)}
}

func getAtt(res, attr string) yaml.MapSlice {
	return yaml.MapSlice{item("Fn::GetAtt", []string{res, attr})}
}

func tag(key, value string) yaml.MapSlice {
	return yaml.MapSlice{
		item("Key", key),
		item("Value", value),
	}
}
