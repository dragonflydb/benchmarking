package infra

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	cfntypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
)

const (
	// Tags applied to every AWS resource created by dfbench.
	dfbenchTagKey   = "CreatedBy"
	dfbenchTagValue = "dfbench"

	// stackWaitTimeout bounds how long a stack create or delete may take
	// to reach a terminal state.
	stackWaitTimeout = 15 * time.Minute
)

// ProvisionParams are the inputs to Provision. Only the SSH public key
// goes to AWS; the private key never leaves the local machine.
type ProvisionParams struct {
	Region           string
	AvailabilityZone string
	ServerArch       string
	ClientArch       string
	ServerInstance   string
	ClientInstance   string
	SSHPublicKey     string
	RunID            string

	// UbuntuVersion selects the Ubuntu release for all instances (empty
	// defaults to 22.04). Newer releases ship a newer glibc.
	UbuntuVersion string

	// Optional replication topology. Zero replicas renders the same
	// template it did before replicas were a thing.
	Replicas        int
	ReplicaInstance string
	ReplicaArch     string
}

// ProvisionResult holds the endpoints of the provisioned instances. Public
// IPs are for SSH from the operator's machine; memtier talks to the
// server's private IP inside the VPC.
type ProvisionResult struct {
	ServerPublicIP  string
	ServerPrivateIP string
	ClientPublicIP  string
	ClientPrivateIP string
	Replicas        []ReplicaEndpoint
	AWSAccount      string
}

// ReplicaEndpoint holds the IPs of a single replica instance.
type ReplicaEndpoint struct {
	PublicIP  string
	PrivateIP string
}

// Provision renders a CloudFormation template for the run and creates the
// stack. On failure CloudFormation rolls back and deletes whatever it
// created. The rendered template is written to disk before the first AWS
// call so it stays auditable even when the run fails.
func Provision(ctx context.Context, p *ProvisionParams, state *SetupState) (*ProvisionResult, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(p.Region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}

	// Fail fast with a clear message when credentials are bad.
	stsClient := sts.NewFromConfig(cfg)
	identity, err := stsClient.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, fmt.Errorf("validate AWS credentials: %w", err)
	}
	fmt.Printf("    AWS Account: %s\n", *identity.Account)

	templateYAML, err := RenderTemplate(TemplateParams{
		RunID:            p.RunID,
		ServerInstance:   p.ServerInstance,
		ClientInstance:   p.ClientInstance,
		ServerArch:       p.ServerArch,
		ClientArch:       p.ClientArch,
		AvailabilityZone: p.AvailabilityZone,
		SSHPublicKey:     p.SSHPublicKey,
		UbuntuVersion:    p.UbuntuVersion,
		Replicas:         p.Replicas,
		ReplicaInstance:  p.ReplicaInstance,
		ReplicaArch:      p.ReplicaArch,
	})
	if err != nil {
		return nil, fmt.Errorf("render template: %w", err)
	}

	templatePath, err := SaveTemplateArtifact(p.RunID, templateYAML)
	if err != nil {
		return nil, fmt.Errorf("save template: %w", err)
	}
	fmt.Printf("    Template: %s\n", templatePath)

	stackName := fmt.Sprintf("dfbench-%s", p.RunID)
	state.StackName = stackName
	if err := state.Save(); err != nil {
		return nil, fmt.Errorf("save state: %w", err)
	}

	cfnClient := cloudformation.NewFromConfig(cfg)

	fmt.Printf("    Creating CloudFormation stack: %s\n", stackName)
	// Override the template's default SSM paths so the AMIs line up with
	// the requested architectures.
	cfnParams := []cfntypes.Parameter{
		{ParameterKey: aws.String("ServerAMI"), ParameterValue: aws.String(ssmPathForArch(p.ServerArch, p.UbuntuVersion))},
		{ParameterKey: aws.String("ClientAMI"), ParameterValue: aws.String(ssmPathForArch(p.ClientArch, p.UbuntuVersion))},
	}
	if p.Replicas > 0 {
		cfnParams = append(cfnParams, cfntypes.Parameter{
			ParameterKey:   aws.String("ReplicaAMI"),
			ParameterValue: aws.String(ssmPathForArch(p.ReplicaArch, p.UbuntuVersion)),
		})
	}
	_, err = cfnClient.CreateStack(ctx, &cloudformation.CreateStackInput{
		StackName:    aws.String(stackName),
		TemplateBody: aws.String(templateYAML),
		Parameters:   cfnParams,
		// DELETE on failure rolls back server-side, so no local cleanup.
		OnFailure: cfntypes.OnFailureDelete,
		Tags: []cfntypes.Tag{
			{Key: aws.String("Name"), Value: aws.String(stackName)},
			{Key: aws.String(dfbenchTagKey), Value: aws.String(dfbenchTagValue)},
			{Key: aws.String("dfbench-run"), Value: aws.String(p.RunID)},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create stack: %w", err)
	}

	fmt.Printf("    Waiting for stack to reach CREATE_COMPLETE (up to %s)...\n", stackWaitTimeout)
	waiter := cloudformation.NewStackCreateCompleteWaiter(cfnClient)
	if err := waiter.Wait(ctx, &cloudformation.DescribeStacksInput{StackName: aws.String(stackName)}, stackWaitTimeout); err != nil {
		// Surface the first failed resource rather than a generic waiter
		// error.
		reason := firstStackFailureReason(ctx, cfnClient, stackName)
		if reason != "" {
			return nil, fmt.Errorf("stack creation failed: %s", reason)
		}
		return nil, fmt.Errorf("wait for stack: %w", err)
	}

	outputs, err := readStackOutputs(ctx, cfnClient, stackName)
	if err != nil {
		return nil, fmt.Errorf("read stack outputs: %w", err)
	}

	result := &ProvisionResult{
		ServerPublicIP:  outputs["ServerPublicIP"],
		ServerPrivateIP: outputs["ServerPrivateIP"],
		ClientPublicIP:  outputs["ClientPublicIP"],
		ClientPrivateIP: outputs["ClientPrivateIP"],
		AWSAccount:      aws.ToString(identity.Account),
	}
	for i := 0; i < p.Replicas; i++ {
		pub := outputs[fmt.Sprintf("Replica%dPublicIP", i)]
		priv := outputs[fmt.Sprintf("Replica%dPrivateIP", i)]
		result.Replicas = append(result.Replicas, ReplicaEndpoint{PublicIP: pub, PrivateIP: priv})
	}
	state.Server.PublicIP = result.ServerPublicIP
	state.Server.PrivateIP = result.ServerPrivateIP
	state.Client.PublicIP = result.ClientPublicIP
	state.Client.PrivateIP = result.ClientPrivateIP
	if p.Replicas > 0 {
		// Reset and rebuild so re-provisions don't keep growing
		// state.Replicas.
		state.Replicas = state.Replicas[:0]
		for i, r := range result.Replicas {
			state.Replicas = append(state.Replicas, InstanceInfo{
				InstanceType: p.ReplicaInstance,
				Arch:         p.ReplicaArch,
				PublicIP:     r.PublicIP,
				PrivateIP:    r.PrivateIP,
			})
			_ = i
		}
	}
	state.AWSAccount = result.AWSAccount
	if err := state.Save(); err != nil {
		return nil, fmt.Errorf("save state: %w", err)
	}

	fmt.Printf("    Server: %s (private: %s)\n", result.ServerPublicIP, result.ServerPrivateIP)
	fmt.Printf("    Client: %s\n", result.ClientPublicIP)
	for i, r := range result.Replicas {
		fmt.Printf("    Replica-%d: %s (private: %s)\n", i, r.PublicIP, r.PrivateIP)
	}

	return result, nil
}

// Destroy deletes the run's CloudFormation stack and the local SSH key
// files. A stack that's already gone counts as success. Any other AWS
// failure is returned without marking the state destroyed, so we never
// report a live stack as deleted.
func Destroy(ctx context.Context, state *SetupState) error {
	if state.StackName == "" {
		fmt.Println("  No stack recorded; nothing to delete.")
	} else {
		cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(state.Config.Region))
		if err != nil {
			return fmt.Errorf("load AWS config: %w", err)
		}
		cfnClient := cloudformation.NewFromConfig(cfg)

		fmt.Printf("  Deleting CloudFormation stack: %s\n", state.StackName)
		_, deleteErr := cfnClient.DeleteStack(ctx, &cloudformation.DeleteStackInput{
			StackName: aws.String(state.StackName),
		})

		// Bail on unrecoverable errors instead of sitting in the waiter.
		// A not-found means the stack is already gone.
		if deleteErr != nil && !isStackNotFound(deleteErr) {
			return fmt.Errorf("delete stack %s: %w", state.StackName, deleteErr)
		}

		fmt.Printf("  Waiting for stack to reach DELETE_COMPLETE (up to %s)...\n", stackWaitTimeout)
		waiter := cloudformation.NewStackDeleteCompleteWaiter(cfnClient)
		waitErr := waiter.Wait(ctx, &cloudformation.DescribeStacksInput{StackName: aws.String(state.StackName)}, stackWaitTimeout)

		if err := classifyStackDeleteResult(state.StackName, deleteErr, waitErr); err != nil {
			return err
		}
		if waitErr != nil && isStackNotFound(waitErr) {
			fmt.Println("  Stack already gone.")
		} else {
			fmt.Println("  Stack deleted.")
		}
	}

	// Key cleanup is non-fatal: the stack is confirmed gone, so a failed
	// unlink shouldn't block the status flip.
	if state.SSH.PrivateKeyPath != "" {
		if err := os.Remove(state.SSH.PrivateKeyPath); err != nil && !os.IsNotExist(err) {
			fmt.Printf("  Warning: remove %s: %v\n", state.SSH.PrivateKeyPath, err)
		}
		pub := state.SSH.PublicKeyPath
		if pub == "" {
			pub = state.SSH.PrivateKeyPath + ".pub"
		}
		if err := os.Remove(pub); err != nil && !os.IsNotExist(err) {
			fmt.Printf("  Warning: remove %s: %v\n", pub, err)
		}
	}

	state.Status = StatusDestroyed
	return state.Save()
}

// classifyStackDeleteResult folds the DeleteStack and waiter errors into
// the single error Destroy should return. "Stack does not exist" from
// either call is success; anything else is a hard failure.
func classifyStackDeleteResult(stackName string, deleteErr, waitErr error) error {
	if deleteErr != nil && !isStackNotFound(deleteErr) {
		return fmt.Errorf("delete stack %s: %w", stackName, deleteErr)
	}
	if waitErr != nil && !isStackNotFound(waitErr) {
		return fmt.Errorf("wait for stack %s deletion: %w", stackName, waitErr)
	}
	return nil
}

// readStackOutputs returns the stack's Outputs block as a map keyed by
// output key.
func readStackOutputs(ctx context.Context, cfnClient *cloudformation.Client, stackName string) (map[string]string, error) {
	out, err := cfnClient.DescribeStacks(ctx, &cloudformation.DescribeStacksInput{
		StackName: aws.String(stackName),
	})
	if err != nil {
		return nil, err
	}
	if len(out.Stacks) == 0 {
		return nil, fmt.Errorf("stack %s not found", stackName)
	}
	result := make(map[string]string, len(out.Stacks[0].Outputs))
	for _, o := range out.Stacks[0].Outputs {
		if o.OutputKey != nil && o.OutputValue != nil {
			result[*o.OutputKey] = *o.OutputValue
		}
	}
	return result, nil
}

// firstStackFailureReason returns the status reason of the first resource
// that entered a *_FAILED state, or "" if none is found.
func firstStackFailureReason(ctx context.Context, cfnClient *cloudformation.Client, stackName string) string {
	out, err := cfnClient.DescribeStackEvents(ctx, &cloudformation.DescribeStackEventsInput{
		StackName: aws.String(stackName),
	})
	if err != nil {
		if !isStackNotFound(err) {
			return ""
		}
		stackID := stackIDForDeletedStack(ctx, cfnClient, stackName)
		if stackID == "" {
			return ""
		}
		out, err = cfnClient.DescribeStackEvents(ctx, &cloudformation.DescribeStackEventsInput{
			StackName: aws.String(stackID),
		})
		if err != nil {
			return ""
		}
	}
	// Events come back newest-first, so scan backwards to find the root
	// cause.
	for i := len(out.StackEvents) - 1; i >= 0; i-- {
		e := out.StackEvents[i]
		status := string(e.ResourceStatus)
		if strings.HasSuffix(status, "_FAILED") && e.ResourceStatusReason != nil {
			res := ""
			if e.LogicalResourceId != nil {
				res = *e.LogicalResourceId
			}
			return fmt.Sprintf("%s (%s): %s", res, status, *e.ResourceStatusReason)
		}
	}
	return ""
}

func stackIDForDeletedStack(ctx context.Context, cfnClient *cloudformation.Client, stackName string) string {
	statuses := []cfntypes.StackStatus{
		cfntypes.StackStatusCreateFailed,
		cfntypes.StackStatusRollbackComplete,
		cfntypes.StackStatusRollbackFailed,
		cfntypes.StackStatusDeleteComplete,
	}
	var bestID string
	var bestCreated time.Time
	var next *string
	for {
		out, err := cfnClient.ListStacks(ctx, &cloudformation.ListStacksInput{
			NextToken:         next,
			StackStatusFilter: statuses,
		})
		if err != nil {
			return ""
		}
		for _, s := range out.StackSummaries {
			if aws.ToString(s.StackName) != stackName || s.StackId == nil {
				continue
			}
			created := aws.ToTime(s.CreationTime)
			if bestID == "" || created.After(bestCreated) {
				bestID = aws.ToString(s.StackId)
				bestCreated = created
			}
		}
		if out.NextToken == nil {
			break
		}
		next = out.NextToken
	}
	return bestID
}

// isStackNotFound reports whether err means the stack does not exist.
func isStackNotFound(err error) bool {
	if err == nil {
		return false
	}
	var ae smithy.APIError
	if errors.As(err, &ae) {
		msg := strings.ToLower(ae.ErrorMessage())
		if strings.Contains(msg, "does not exist") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(err.Error()), "does not exist")
}
