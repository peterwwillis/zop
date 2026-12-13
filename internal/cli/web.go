package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/webui"
)

func newWebCmd(gf *globalFlags) *cobra.Command {
	var addr, logFile string
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Start the zop web UI server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Capture the operator's terminal BEFORE NewLogManager replaces
			// os.Stderr with its capture pipe. The one-time bootstrap admin
			// password is printed here: anything written through log goes into
			// the buffer and log file that GET /api/logs serves to every
			// authenticated user.
			operatorStderr := os.Stderr

			// Always create the log manager: it captures stderr into a
			// circular buffer for /api/logs even when --log-file is not
			// passed. Without it the web UI Logs window stayed empty.
			logManager, err := webui.NewLogManager(logFile)
			if err != nil {
				return fmt.Errorf("initializing log manager: %w", err)
			}
			defer logManager.Close()

			controller, err := zopapp.NewController(gf.configFile, "web", gf.agent, zopapp.WithTTS(true))
			if err != nil {
				return fmt.Errorf("initializing controller: %w", err)
			}
			defer controller.Close()

			server, err := webui.NewServer(addr, controller, logManager)
			if err != nil {
				return fmt.Errorf("creating server: %w", err)
			}
			// On a fresh install the generated admin password is shown once, on
			// the operator's terminal only.
			server.PrintGeneratedPasswordNotice(operatorStderr)
			return server.ListenAndServe()
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:8080", "address to listen on (use 0.0.0.0:8080 to expose to the network)")
	cmd.Flags().StringVar(&logFile, "log-file", "", "path to a log file for persistent logging")
	return cmd
}
