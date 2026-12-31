package main

import (
	"github.com/spf13/cobra"

	"github.com/apex-nerd-labs/issue-factory/internal/version"
)

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version, commit, build date and Go version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.Print(version.Get().String())
			return nil
		},
	}
}
