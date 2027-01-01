package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

func (a *application) currentCommand() *cobra.Command {
	return &cobra.Command{
		Use: "current", Short: "Print the active workstream's display name", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			selection, err := a.resolve(cmd)
			if err != nil {
				return err
			}
			if selection.Workstream == nil {
				return errors.New("select a workstream first")
			}
			if a.json {
				return a.output(cmd, handoff(selection))
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), selection.Workstream.Name)
			return err
		},
	}
}
