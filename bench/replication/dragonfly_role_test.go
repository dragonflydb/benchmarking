package replication

import (
	"strings"
	"testing"
)

func TestBuildMasterStartCmd_Baseline(t *testing.T) {
	got := BuildMasterStartCmd(nil)
	for _, must := range []string{
		"nohup dragonfly",
		"--proactor_threads=$THREADS",
		"--port 6379",
		"/tmp/dragonfly-master.log",
		"/tmp/dragonfly-master.pid",
	} {
		if !strings.Contains(got, must) {
			t.Errorf("master start cmd missing %q; got:\n%s", must, got)
		}
	}
	if strings.Contains(got, "--replicaof") {
		t.Errorf("master start cmd unexpectedly contains --replicaof:\n%s", got)
	}
}

func TestBuildMasterStartCmd_WithFlags(t *testing.T) {
	got := BuildMasterStartCmd([]string{"--cache_mode=true", "--maxmemory=8gb"})
	if !strings.Contains(got, "--cache_mode=true") {
		t.Errorf("missing --cache_mode=true in:\n%s", got)
	}
	if !strings.Contains(got, "--maxmemory=8gb") {
		t.Errorf("missing --maxmemory=8gb in:\n%s", got)
	}
}

func TestBuildReplicaStartCmd_WithCompression(t *testing.T) {
	got := BuildReplicaStartCmd("10.0.1.5", []string{"--replication_stream_compression=zstd"})
	if !strings.Contains(got, "--replicaof=10.0.1.5:6379") {
		t.Errorf("missing --replicaof=10.0.1.5:6379 in:\n%s", got)
	}
	if strings.Contains(got, "--replicaof=10.0.1.5 6379") {
		t.Errorf("replicaof must be colon-separated, got space form in:\n%s", got)
	}
	if !strings.Contains(got, "--replication_stream_compression=zstd") {
		t.Errorf("missing compression flag in:\n%s", got)
	}
	idxReplicaof := strings.Index(got, "--replicaof")
	idxUserFlag := strings.Index(got, "--replication_stream_compression")
	if idxReplicaof < 0 || idxUserFlag < 0 || idxReplicaof > idxUserFlag {
		t.Errorf("--replicaof must precede user flags (%d vs %d):\n%s", idxReplicaof, idxUserFlag, got)
	}
	if !strings.Contains(got, "/tmp/dragonfly-replica.log") {
		t.Errorf("replica log path missing:\n%s", got)
	}
}

func TestBuildStopCmd(t *testing.T) {
	got := BuildStopCmd("dragonfly-master")
	if !strings.Contains(got, "/tmp/dragonfly-master.pid") {
		t.Errorf("missing pid-file reference:\n%s", got)
	}
	if !strings.Contains(got, "kill $(cat /tmp/dragonfly-master.pid)") {
		t.Errorf("missing kill invocation:\n%s", got)
	}
}

func TestNoSelfKillPkill(t *testing.T) {
	scripts := map[string]string{
		"master":   BuildMasterStartCmd(nil),
		"replica":  BuildReplicaStartCmd("10.0.0.1", nil),
		"stop":     BuildStopCmd("dragonfly-master"),
		"stop-rep": BuildStopCmd("dragonfly-replica"),
	}
	for name, s := range scripts {
		if strings.Contains(s, "pkill -f") {
			t.Errorf("%s: script uses `pkill -f` which can match its own shell's cmdline; use `pkill -x <name>` instead:\n%s", name, s)
		}
		if !strings.Contains(s, "pkill -x dragonfly") {
			t.Errorf("%s: expected `pkill -x dragonfly` for safe process-name match:\n%s", name, s)
		}
	}
}
