package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/peterwwillis/zop/internal/chat"
)

func newChatCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "chat",
		Short: "Manage chat sessions",
	}
	cmd.AddCommand(newChatListCmd(gf))
	cmd.AddCommand(newChatShowCmd(gf))
	cmd.AddCommand(newChatDeleteCmd(gf))
	cmd.AddCommand(newChatSearchCmd(gf))
	cmd.AddCommand(newChatExportCmd(gf))
	return cmd
}

func newChatListCmd(_ *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all chat sessions",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			mgr, err := chat.NewManager("")
			if err != nil {
				return err
			}
			names, err := mgr.List()
			if err != nil {
				return err
			}
			if len(names) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No chat sessions found.")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "SESSION")
			for _, n := range names {
				fmt.Fprintln(w, n)
			}
			return w.Flush()
		},
	}
}

// truncateForDisplay caps content to max runes, appending an ellipsis when
// truncated. It operates on runes so multi-byte characters are never split
// mid-sequence.
func truncateForDisplay(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

func newChatShowCmd(_ *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "show <session>",
		Short: "Show the messages in a chat session",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, err := chat.NewManager("")
			if err != nil {
				return err
			}
			// A missing session is a failure, not an empty one: `zop chat show
			// typo` used to exit 0, so a script could not tell it read nothing.
			exists, err := mgr.Exists(args[0])
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("session %q does not exist", args[0])
			}
			msgs, err := mgr.Get(args[0])
			if err != nil {
				return err
			}
			if len(msgs) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "Session is empty.")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ROLE\tCONTENT")
			for _, m := range msgs {
				content := m.Content
				if len(content) > 80 {
					content = truncateForDisplay(content, 77)
				}
				fmt.Fprintf(w, "%s\t%s\n", m.Role, content)
			}
			return w.Flush()
		},
	}
}

func newChatSearchCmd(_ *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "search <query>",
		Short: "Search session messages",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, err := chat.NewManager("")
			if err != nil {
				return err
			}
			matches, err := mgr.Search(args[0])
			if err != nil {
				return err
			}
			if len(matches) == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "No matches.")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "SESSION\tROLE\tMATCH")
			for _, m := range matches {
				fmt.Fprintf(w, "%s\t%s\t%s\n", m.Session, m.Role, m.Excerpt)
			}
			return w.Flush()
		},
	}
}

func newChatExportCmd(_ *globalFlags) *cobra.Command {
	var outFile string
	cmd := &cobra.Command{
		Use:   "export <session>",
		Short: "Export a chat session as Markdown",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, err := chat.NewManager("")
			if err != nil {
				return err
			}
			markdown, err := mgr.ExportMarkdown(args[0])
			if err != nil {
				if errors.Is(err, chat.ErrNotExist) {
					return fmt.Errorf("session %q does not exist", args[0])
				}
				return err
			}
			if outFile == "" {
				_, err = io.WriteString(cmd.OutOrStdout(), markdown)
				return err
			}
			if err := os.WriteFile(outFile, []byte(markdown), 0600); err != nil {
				return fmt.Errorf("writing %q: %w", outFile, err)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Exported session %q to %s\n", args[0], outFile)
			return nil
		},
	}
	cmd.Flags().StringVarP(&outFile, "output", "o", "", "write the Markdown to this file instead of stdout")
	return cmd
}

func newChatDeleteCmd(_ *globalFlags) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "delete <session>",
		Short: "Delete a chat session",
		Long: `Delete a chat session and its transcript.

Without --force the deletion asks for a "y" answer. The question is only
printed when stdin is a terminal, so "echo y | zop chat delete name" works;
reading nothing (an empty or closed stdin) is an error instead of a silent
success. Pass --force to skip the confirmation entirely.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, err := chat.NewManager("")
			if err != nil {
				return err
			}
			if !force {
				confirmed, err := confirmDeletion(cmd, args[0])
				if err != nil {
					return err
				}
				if !confirmed {
					fmt.Fprintln(cmd.OutOrStdout(), "Aborted.")
					return nil
				}
			}
			if err := mgr.Delete(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Session %q deleted.\n", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVarP(&force, "force", "f", false, "skip confirmation")
	return cmd
}

// confirmDeletion asks whether the named session may be deleted. The question
// goes to stderr and is printed only for a terminal, so a piped run does not
// get a prompt nobody can see. The answer is read from the command's stdin
// (not os.Stdin) so the caller controls the input.
//
// Reading nothing at all is an error: the old code answered "could not read
// input; aborting" with exit status 0, which told a script the delete had
// worked (ding-6611b6ff).
func confirmDeletion(cmd *cobra.Command, name string) (bool, error) {
	in := cmd.InOrStdin()
	if isTerminal(in) {
		fmt.Fprintf(cmd.ErrOrStderr(), "Delete session %q? [y/N] ", name)
	}

	answer, err := bufio.NewReader(in).ReadString('\n')
	answer = strings.TrimSpace(answer)
	if err != nil && answer == "" {
		if errors.Is(err, io.EOF) {
			return false, fmt.Errorf("cannot confirm deletion of %q: nothing was read from stdin; pass --force to delete without confirmation", name)
		}
		return false, fmt.Errorf("reading confirmation: %w", err)
	}
	return answer == "y" || answer == "Y", nil
}
