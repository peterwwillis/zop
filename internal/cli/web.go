package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/webui"
)

func newWebCmd(gf *globalFlags) *cobra.Command {
	var addr string
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Start the zop web UI server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			controller, err := zopapp.NewController(gf.configFile, "web", gf.agent)
			if err != nil {
				return fmt.Errorf("initializing controller: %w", err)
			}
			defer controller.Close()

			server, err := webui.NewServer(addr, controller)
			if err != nil {
				return fmt.Errorf("creating server: %w", err)
			}
			return server.ListenAndServe()
		},
	}
	cmd.Flags().StringVar(&addr, "addr", ":8080", "address to listen on")
	return cmd
}
