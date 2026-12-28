package server

import (
	"context"
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/config"
	"github.com/rs/zerolog"
)

// Serve runs app on addr until ctx ends and the drain that follows is
// over, logging each step. cfg is the fiber.listen section, and ctx is
// what turns a signal into the end of the service:
//
//	ctx, stop := signal.NotifyContext(context.Background(),
//		syscall.SIGINT, syscall.SIGTERM)
//	defer stop()
//	err := server.Serve(ctx, log, app, cfg.Addr(), cfg.Listen)
//
// It returns nil after a shutdown, and otherwise what stopped the server:
// the bind or the TLS key pair failed, or fasthttp hit an unrecoverable
// error.
//
// A drain that outruns fiber.listen.shutdown_timeout is logged as an error
// and still returns nil: a slow request is not a failed process, and a
// routine redeploy should not look like a crash. The requests it cuts off
// go on running, so they lose a database the caller closes next.
//
// The shutdown is Fiber's, through GracefulContext. Since Fiber v3.7.0,
// Listen returns only once that drain has finished or run out of time, and
// a ctx that ends before the listener is up still stops it. The drain's
// error reaches only the OnPostShutdown hooks, so it is logged there. A
// preforked server cannot drain this way; config.NewListenConfig says why
// at EnablePrefork.
func Serve(
	ctx context.Context,
	log zerolog.Logger,
	app *fiber.App,
	addr string,
	cfg *config.ListenConfig,
) error {
	// A copy, so setting the context does not write into cfg.
	listenCfg := *cfg.ListenConfig
	listenCfg.GracefulContext = ctx

	timeout := cfg.ShutdownTimeout
	app.Hooks().OnPreShutdown(func() error {
		log.Info().Dur("timeout", timeout).
			Msg("shutdown signal received, draining")
		return nil
	})
	app.Hooks().OnPostShutdown(func(err error) error {
		// fasthttp returns the deadline's error when requests were still
		// in flight, and otherwise the error from closing a listener.
		switch {
		case err == nil:
			log.Info().Msg("server stopped cleanly")
		case errors.Is(err, context.DeadlineExceeded):
			log.Error().Err(err).Dur("timeout", timeout).
				Msg("graceful shutdown timed out, " +
					"in-flight requests were cut off")
		default:
			log.Error().Err(err).
				Msg("graceful shutdown failed to close a listener")
		}
		return nil
	})

	log.Info().Str("addr", addr).Msg("starting http server")
	err := app.Listen(addr, listenCfg)
	if err != nil && ctx.Err() != nil {
		log.Error().Err(err).
			Msg("listener failed as the shutdown signal arrived")
		return nil
	}
	return err
}
