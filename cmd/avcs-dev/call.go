package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"

	"avcs/pkg/agentclient"
	"avcs/pkg/brand"
	"avcs/pkg/rpcproto"
)

// agent is a connection to an agent, greeted as the client "dev".
type agent struct {
	c   *agentclient.Client
	pid int
}

// connect opens the pipe and says hello.
func connect(ctx context.Context, pipe string) (*agent, error) {
	c, err := agentclient.Dial(ctx, pipe)
	if err != nil {
		return nil, fmt.Errorf("connect to the agent: %w", err)
	}
	var hello rpcproto.HelloResult
	p := rpcproto.HelloParams{Client: rpcproto.ClientDev, ClientVersion: brand.Version}
	if err := c.Call(ctx, rpcproto.MethodAgentHello, p, &hello, nil); err != nil {
		_ = c.Close() // the failure of the call is the one to report
		return nil, fmt.Errorf("agent.hello: %w", err)
	}
	return &agent{c: c, pid: hello.PID}, nil
}

// connectUser connects to the agent of the current user (or of AVCS_PIPE_NAME).
func connectUser(ctx context.Context) (*agent, error) {
	pipe, err := agentclient.Ensure(ctx)
	if err != nil {
		return nil, err
	}
	return connect(ctx, pipe)
}

func (a *agent) close() { _ = a.c.Close() } // the command is over

func (a *agent) call(ctx context.Context, method string, params, out any) error {
	if err := a.c.Call(ctx, method, params, out, nil); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}

// opID names a long operation.
func opID() string { return uuid.NewString() }

// callCmd is "call <method> [json|-]". The params are never printed: they may hold a password.
func callCmd(ctx context.Context, args []string, e env) error {
	if len(args) < 1 || len(args) > 2 {
		return errUsage
	}
	raw := []byte("{}")
	if len(args) == 2 {
		raw = []byte(args[1])
		if args[1] == "-" {
			b, err := io.ReadAll(io.LimitReader(e.in, rpcproto.MaxFrameSize))
			if err != nil {
				return fmt.Errorf("read the params: %w", err)
			}
			raw = b
		}
	}
	if !json.Valid(raw) {
		return errors.New("the params are not JSON")
	}
	a, err := connectUser(ctx)
	if err != nil {
		return err
	}
	defer a.close()
	var res json.RawMessage
	err = a.c.Call(ctx, args[0], json.RawMessage(raw), &res, func(p rpcproto.Progress) {
		// Progress is best effort.
		_, _ = fmt.Fprintf(e.errOut, "%s %d/%d files, %d/%d bytes %s\n", p.Stage, p.FilesDone, p.FilesTotal, p.BytesDone, p.BytesTotal, p.Message)
	})
	if err != nil {
		var re *rpcproto.Error
		if errors.As(err, &re) && len(re.Details) > 0 {
			_ = printJSON(e.errOut, re.Details) // the error itself follows
		}
		return err
	}
	return printJSON(e.out, res)
}
