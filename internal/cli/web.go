package cli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/webui"
)

// webShutdownTimeout bounds the graceful shutdown of the web server.
const webShutdownTimeout = 15 * time.Second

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

			// Serve until the operator stops us, then shut down in order: the
			// HTTP server drains first (in-flight turns keep their controllers),
			// and only then are the per-session controllers, this controller,
			// and the log manager released by the deferred calls above. Without
			// this the session controllers were never closed at all.
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			serveErr := make(chan error, 1)
			go func() { serveErr <- server.ListenAndServe() }()

			select {
			case err := <-serveErr:
				return err
			case <-ctx.Done():
				shutdownCtx, cancel := context.WithTimeout(context.Background(), webShutdownTimeout)
				defer cancel()
				// A shutdown error means in-flight work outlived the grace
				// period; the listener is closed either way, so report it and
				// exit normally rather than making Ctrl-C look like a crash.
				if shutdownErr := server.Shutdown(shutdownCtx); shutdownErr != nil {
					log.Printf("[zop] web server shutdown: %v", shutdownErr)
				}
				if err := <-serveErr; err != nil && !errors.Is(err, context.Canceled) {
					return err
				}
				return nil
			}
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:8080", "address to listen on (use 0.0.0.0:8080 to expose to the network)")
	cmd.Flags().StringVar(&logFile, "log-file", "", "path to a log file for persistent logging")
	return cmd
}
