package replication

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dragonflydb/benchmarking/bench"
	"github.com/dragonflydb/benchmarking/infra"
	"github.com/dragonflydb/benchmarking/remote"
)

// TerminationReason values emitted into ReplicationCase.
const (
	TerminationTimeout   = "timeout"
	TerminationError     = "error"
	TerminationDisconnec = "replica_disconnect"
	TerminationContext   = "ctx_cancelled"
)

// Run executes the full replication scenario against an existing dfbench
// setup. The setup must be ready and have at least one replica provisioned.
func Run(ctx context.Context, state *infra.SetupState, cfg *ReplicationConfig, out io.Writer) (*ReplicationRunResults, error) {
	if len(state.Replicas) == 0 {
		return nil, fmt.Errorf("setup %q has no replicas; re-run 'dfbench setup --replicas 1' first", state.ID)
	}
	if len(cfg.Cases) == 0 {
		return nil, fmt.Errorf("no cases configured")
	}

	serverSSH := remote.NewSSHClient(state.SSH.PrivateKeyPath, state.Server.PublicIP, state.SSH.User)
	clientSSH := remote.NewSSHClient(state.SSH.PrivateKeyPath, state.Client.PublicIP, state.SSH.User)
	replicaSSH := remote.NewSSHClient(state.SSH.PrivateKeyPath, state.Replicas[0].PublicIP, state.SSH.User)
	defer serverSSH.Close()
	defer clientSSH.Close()
	defer replicaSSH.Close()

	fmt.Fprintf(out, "[1/4] Ensuring dfly_bench is installed on client (ref=%s)...\n", cfg.DflyRef)
	if err := bench.InstallDflyBench(ctx, clientSSH, cfg.DflyRef); err != nil {
		return nil, fmt.Errorf("install dfly_bench: %w", err)
	}

	run := &ReplicationRunResults{
		Scenario:        "replication",
		RunID:           time.Now().UTC().Format("20060102-150405"),
		SetupID:         state.ID,
		CreatedAt:       time.Now().UTC(),
		Region:          state.Config.Region,
		MasterInstance:  state.Server.InstanceType,
		ReplicaInstance: state.Replicas[0].InstanceType,
		ClientInstance:  state.Client.InstanceType,
		DflyBenchRef:    cfg.DflyRef,
	}

	for i, c := range cfg.Cases {
		fmt.Fprintf(out, "\n[2/4] Case %d/%d: %s\n", i+1, len(cfg.Cases), c.Name)
		caseResult, err := runCase(ctx, out, state, cfg, c, serverSSH, clientSSH, replicaSSH)
		if err != nil {
			// Record the partial case before bubbling up.
			if caseResult == nil {
				caseResult = &ReplicationCase{Name: c.Name, TerminationReason: TerminationError}
			}
			run.Cases = append(run.Cases, *caseResult)
			run.CompletedAt = time.Now().UTC()
			return run, err
		}
		run.Cases = append(run.Cases, *caseResult)
	}

	run.CompletedAt = time.Now().UTC()

	fmt.Fprintln(out, "\n[3/4] Writing results...")
	if err := persistResults(cfg.OutputDir, run); err != nil {
		return run, fmt.Errorf("persist results: %w", err)
	}
	fmt.Fprintf(out, "      results.json + benchmark_results.csv -> %s\n", cfg.OutputDir)

	fmt.Fprintln(out, "[4/4] Done.")
	return run, nil
}

// runCase executes one case of the QPS sweep, mirroring
// playground/replication-bench/benchmark.py: start master, preload, start
// replica and wait for stable sync, run load while collecting samples,
// stop both processes, FLUSHALL.
func runCase(
	ctx context.Context,
	out io.Writer,
	state *infra.SetupState,
	cfg *ReplicationConfig,
	c Case,
	serverSSH, clientSSH, replicaSSH *remote.SSHClient,
) (*ReplicationCase, error) {
	res := &ReplicationCase{
		Name:         c.Name,
		MasterFlags:  append([]string{}, cfg.MasterFlags...),
		ReplicaFlags: append([]string{}, cfg.ReplicaFlags...),
	}

	fmt.Fprintln(out, "      Starting Dragonfly master...")
	if _, err := serverSSH.Execute(ctx, BuildMasterStartCmd(cfg.MasterFlags)); err != nil {
		return res, fmt.Errorf("start master: %w", err)
	}
	defer func() {
		_, _ = serverSSH.Execute(context.Background(), BuildStopCmd("dragonfly-master"))
	}()

	// The master listens on a VPC-private address, so RESP is tunneled
	// through the server's SSH session.
	masterPriv := state.Server.PrivateIP
	if err := waitForRESPVia(ctx, serverSSH, "127.0.0.1", 6379, 30*time.Second); err != nil {
		return res, fmt.Errorf("master not responding: %w", err)
	}

	// Flush before preload so the case doesn't inherit residual state
	// from a prior run.
	preMaster, err := DialVia(serverSSH, "127.0.0.1", 6379, 5*time.Second)
	if err != nil {
		return res, fmt.Errorf("dial master (pre-flush): %w", err)
	}
	if err := preMaster.FlushAll(30 * time.Second); err != nil {
		preMaster.Close()
		return res, fmt.Errorf("pre-preload flushall: %w", err)
	}
	preMaster.Close()

	// Preload runs on the client instance, which is inside the VPC, so
	// the private IP is the right address.
	res.PreloadArgs = BuildDflyBenchArgs(masterPriv, 6379, "preload", cfg, c)
	fmt.Fprintf(out, "      Preloading %d keys (value size=%d bytes)...\n", cfg.PreloadKeys, cfg.ValueSize)
	if _, err := clientSSH.Execute(ctx, res.PreloadArgs); err != nil {
		return res, fmt.Errorf("preload: %w", err)
	}

	// Set the READY sentinel for the replica.
	master, err := DialVia(serverSSH, "127.0.0.1", 6379, 5*time.Second)
	if err != nil {
		return res, fmt.Errorf("dial master: %w", err)
	}
	defer master.Close()
	if err := master.Set(5*time.Second, "READY", "true"); err != nil {
		return res, fmt.Errorf("set READY: %w", err)
	}

	fmt.Fprintln(out, "      Starting Dragonfly replica...")
	replicaCmd := BuildReplicaStartCmd(masterPriv, cfg.ReplicaFlags)
	if _, err := replicaSSH.Execute(ctx, replicaCmd); err != nil {
		return res, fmt.Errorf("start replica: %w", err)
	}
	defer func() {
		_, _ = replicaSSH.Execute(context.Background(), BuildStopCmd("dragonfly-replica"))
	}()

	// Watch the replica log for the stable-sync marker to record
	// sync_duration_ms. A missing marker is a warning, not a failure:
	// Dragonfly's log text has changed before.
	syncStart := time.Now()
	syncCtx, syncCancel := context.WithTimeout(ctx, 2*time.Minute)
	if err := waitForStableSync(syncCtx, replicaSSH); err != nil {
		fmt.Fprintf(out, "      (warning: didn't see stable-sync marker: %v)\n", err)
	} else {
		res.SyncDurationMs = time.Since(syncStart).Milliseconds()
		fmt.Fprintf(out, "      stable-sync reached after %dms\n", res.SyncDurationMs)
	}
	syncCancel()

	res.LoadArgs = BuildDflyBenchArgs(masterPriv, 6379, "load", cfg, c)
	fmt.Fprintf(out, "      Running load for %s...\n", cfg.TestTime)
	loadCtx, loadCancel := context.WithTimeout(ctx, cfg.TestTime+30*time.Second)
	defer loadCancel()
	samples, errCh := RunDflyBenchStream(loadCtx, clientSSH, res.LoadArgs)

	// Drain samples while watching master INFO replication for replica
	// disconnects. pollDone is closed when the poller returns; RESPClient
	// is not safe for concurrent use, so master must not be reused until
	// then.
	disconnect := make(chan struct{})
	pollDone := make(chan struct{})
	go func() {
		defer close(pollDone)
		// connected_slaves dropping to 0 after having been seen at 1+
		// counts as a disconnect.
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		seenSlave := false
		for {
			select {
			case <-loadCtx.Done():
				return
			case <-ticker.C:
				info, err := master.Info(3*time.Second, "replication")
				if err != nil {
					continue
				}
				n := ConnectedSlaves(info)
				if n > 0 {
					seenSlave = true
				}
				if seenSlave && n == 0 {
					close(disconnect)
					return
				}
			}
		}
	}()

	termReason := TerminationTimeout
drain:
	for {
		select {
		case s, ok := <-samples:
			if !ok {
				// dfly_bench exited on its own (end of test_time).
				break drain
			}
			res.Series = append(res.Series, s)
		case <-disconnect:
			termReason = TerminationDisconnec
			loadCancel()
			<-errCh // wait for stream goroutine to finish
			break drain
		case <-ctx.Done():
			termReason = TerminationContext
			loadCancel()
			<-errCh
			break drain
		}
	}
	// Surface a stream error unless a more specific termination reason
	// was already recorded.
	select {
	case e := <-errCh:
		if e != nil && termReason == TerminationTimeout {
			termReason = TerminationError
			res.TerminationReason = termReason
			return res, fmt.Errorf("load stream: %w", e)
		}
	default:
	}
	res.TerminationReason = termReason

	// Wait for the poller to stop before reusing master: a concurrent
	// Info call would interleave RESP framing and deadlock FlushAll.
	loadCancel()
	<-pollDone

	fmt.Fprintln(out, "      FLUSHALL on master...")
	if err := master.FlushAll(30 * time.Second); err != nil {
		fmt.Fprintf(out, "      (warning: FLUSHALL failed: %v)\n", err)
	}

	return res, nil
}

// waitForRESPVia polls host:port through an SSH tunnel until PING succeeds
// or the timeout expires.
func waitForRESPVia(ctx context.Context, t Tunneler, host string, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c, err := DialVia(t, host, port, 2*time.Second)
		if err == nil {
			perr := c.Ping(2 * time.Second)
			c.Close()
			if perr == nil {
				return nil
			}
		}
		time.Sleep(1 * time.Second)
	}
	return fmt.Errorf("timeout after %s", timeout)
}

// waitForStableSync polls the replica's log file until the "Transitioned
// into stable sync" marker appears or ctx expires.
func waitForStableSync(ctx context.Context, replicaSSH *remote.SSHClient) error {
	script := `
for i in $(seq 1 240); do
  if grep -q 'Transitioned into stable sync' /tmp/dragonfly-replica.log 2>/dev/null; then
    echo "stable-sync observed"
    exit 0
  fi
  sleep 0.5
done
echo "stable-sync NOT observed after 120s" >&2
exit 1
`
	_, err := replicaSSH.Execute(ctx, script)
	return err
}

func persistResults(dir string, r *ReplicationRunResults) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	jsonPath := filepath.Join(dir, "results.json")
	if f, err := os.Create(jsonPath); err != nil {
		return fmt.Errorf("create json: %w", err)
	} else {
		defer f.Close()
		if err := WriteJSON(f, r); err != nil {
			return fmt.Errorf("write json: %w", err)
		}
	}
	csvPath := filepath.Join(dir, "benchmark_results.csv")
	if f, err := os.Create(csvPath); err != nil {
		return fmt.Errorf("create csv: %w", err)
	} else {
		defer f.Close()
		if err := WriteCSV(f, r); err != nil {
			return fmt.Errorf("write csv: %w", err)
		}
	}
	return nil
}

// StringifyFlags joins flags with spaces for display.
func StringifyFlags(flags []string) string {
	if len(flags) == 0 {
		return "(none)"
	}
	return strings.Join(flags, " ")
}
