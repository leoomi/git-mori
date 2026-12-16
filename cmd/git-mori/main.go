// Command git-mori manages git worktrees across multiple repositories.
// Installed on PATH, it also runs as "git mori".
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/leoomi/git-mori/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Execute(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
