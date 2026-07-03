package engine

import (
	"context"
	"fmt"

	"github.com/dragonflydb/benchmarking/remote"
)

// Engine manages the lifecycle of a database engine on the remote server
// instance over SSH. Flush and Version must not be called before Install
// has completed.
type Engine interface {
	Name() string
	Install(ctx context.Context, ssh *remote.SSHClient) error
	Start(ctx context.Context, ssh *remote.SSHClient) error
	Stop(ctx context.Context, ssh *remote.SSHClient) error
	Flush(ctx context.Context, ssh *remote.SSHClient) error
	Version() string
	Port() int
}

// New returns the Engine implementation for the given name.
func New(name string) (Engine, error) {
	switch name {
	case "dragonfly":
		return &Dragonfly{}, nil
	case "redis":
		return NewRedisLike("redis", "redis/redis", "redis-server", "redis-cli"), nil
	case "valkey":
		return NewRedisLike("valkey", "valkey-io/valkey", "valkey-server", "valkey-cli"), nil
	default:
		return nil, fmt.Errorf("unknown engine: %s", name)
	}
}
