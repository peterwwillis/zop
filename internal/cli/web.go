package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/tts"
	"github.com/peterwwillis/zop/internal/webui"
)

func newWebCmd(gf *globalFlags) *cobra.Command {
	var addr, logFile string
	var enableTTS bool
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Start the zop web UI server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			var logManager *webui.LogManager
			if logFile != "" {
				var err error
				logManager, err = webui.NewLogManager(logFile)
				if err != nil {
					return fmt.Errorf("initializing log manager: %w", err)
				}
				defer logManager.Close()
			}

			controller, err := zopapp.NewController(gf.configFile, "web", gf.agent)
			if err != nil {
				return fmt.Errorf("initializing controller: %w", err)
			}
			defer controller.Close()

			if !enableTTS {
				controller.DisableTTS()
			}

			server, err := webui.NewServer(addr, controller, logManager)
			if err != nil {
				return fmt.Errorf("creating server: %w", err)
			}
			return server.ListenAndServe()
		},
	}
	cmd.Flags().StringVar(&addr, "addr", ":8080", "address to listen on")
	cmd.Flags().StringVar(&logFile, "log-file", "", "path to a log file for persistent logging")
	cmd.Flags().BoolVar(&enableTTS, "tts", tts.IsBuiltIn(), "enable text-to-speech support")
	return cmd
}
