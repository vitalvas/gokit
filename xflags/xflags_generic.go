package xflags

import "context"

// BindCommand builds a command whose options are the tagged fields of a new *T,
// which must be a struct. The returned *T is the pointer that run receives,
// along with the command's trailing positional arguments. The command has no
// parent until attached with AddCommand. Without a config, use NewCommand and
// SetRun instead.
func BindCommand[T any](name, short string, run func(ctx context.Context, cmd *Command, cfg *T, args []string) error) (*T, *Command, error) {
	cfg := new(T)
	cmd := NewCommand(name, short)
	if err := cmd.AddOptions(cfg); err != nil {
		return nil, nil, err
	}
	if run != nil {
		cmd.run = func(ctx context.Context, c *Command, args []string) error { return run(ctx, c, cfg, args) }
	}
	return cfg, cmd, nil
}

// BindRoot is BindCommand for the parser's root command. Execute calls run when
// no subcommand is selected.
func BindRoot[T any](p *Parser, run func(ctx context.Context, cmd *Command, cfg *T, args []string) error) (*T, error) {
	cfg := new(T)
	if err := p.AddOptions(cfg); err != nil {
		return nil, err
	}
	if run != nil {
		p.run = func(ctx context.Context, c *Command, args []string) error { return run(ctx, c, cfg, args) }
	}
	return cfg, nil
}
