// Workstream builds and runs agentic workflows with human handoffs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/LinuxAd/multi-tasker/internal/config"
	"github.com/LinuxAd/multi-tasker/internal/engine"
	"github.com/LinuxAd/multi-tasker/internal/library"
	"github.com/LinuxAd/multi-tasker/internal/server"
	"github.com/LinuxAd/multi-tasker/internal/telemetry"
	"github.com/LinuxAd/multi-tasker/internal/workflow"
	"github.com/LinuxAd/multi-tasker/web"
)

const usage = `Workstream runs agentic workflows with human handoffs.

Usage:
  workstream [--port 4400] [--no-open]   start the app
  workstream validate <file>...          check workflow files

Data is kept in ~/.workstream, or $WORKSTREAM_HOME if set.
`

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) > 1 && os.Args[1] == "validate" {
		os.Exit(validate(os.Args[2:]))
	}
	if len(os.Args) == 4 && os.Args[1] == "watch-step" {
		if err := engine.WatchStep(os.Stdout, os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
		return
	}
	port := flag.Int("port", 4400, "port to listen on")
	noOpen := flag.Bool("no-open", false, "do not open a browser")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	if flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := serve(*port, !*noOpen); err != nil {
		log.Fatal(err)
	}
}

func validate(files []string) int {
	if len(files) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	code := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			fmt.Println(err)
			code = 1
			continue
		}
		_, issues := workflow.Parse(b)
		if len(issues) == 0 {
			fmt.Printf("ok    %s\n", f)
			continue
		}
		code = 1
		fmt.Printf("FAIL  %s\n", f)
		for _, i := range issues {
			fmt.Printf("      %s\n", i)
		}
	}
	return code
}

func serve(port int, open bool) error {
	home := os.Getenv("WORKSTREAM_HOME")
	if home == "" {
		home = "~/.workstream"
	}
	cfg, err := config.Open(config.Expand(home))
	if err != nil {
		return err
	}
	dist, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return err
	}
	// Listen before loading runs, so that a second copy stops here and does
	// not mark the first copy's runs as interrupted.
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	url := fmt.Sprintf("http://localhost:%d", port)
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("port %d is in use. Workstream may already be running at %s, or choose another with --port", port, url)
	} else if err != nil {
		return err
	}

	metrics := telemetry.Open(cfg.Home, cfg.Get().Telemetry)
	defer metrics.Close()
	s := &server.Server{Config: cfg, Library: &library.Library{Config: cfg}, Hub: server.NewHub(), Dist: dist, Port: port, Telemetry: metrics}
	s.Engine, err = engine.New(engine.Options{
		Dir:          filepath.Join(cfg.Home, "runs"),
		Harness:      s.Harness,
		ResolveAgent: s.ResolveAgent,
		MaxParallel:  func() int { return cfg.Get().MaxParallel },
		OnUpdate:     s.Hub.Publish,
		Telemetry:    metrics,
		Notify: func(run engine.Summary, message string) {
			if cfg.Get().Notifications {
				notify(run.Title, message)
			}
		},
		StartChild: s.StartChild,
		WatchRun:   s.WatchRun,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Handler: s.Handler(), BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		stop() // a second Ctrl-C quits at once
		timeout, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(timeout)
	}()
	log.Printf("Workstream is running at %s", url)
	if open {
		openBrowser(url)
	}
	err = srv.Serve(l)
	log.Print("Stopping steps that are still running")
	s.Engine.Close()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func openBrowser(url string) {
	cmd := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmd = "open"
	}
	if err := exec.Command(cmd, url).Run(); err != nil {
		log.Printf("could not open a browser: %v", err)
	}
}

func notify(title, message string) {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		// The text is passed as arguments, never as part of the script.
		cmd = exec.Command("osascript", "-e", "on run argv", "-e",
			`display notification (item 2 of argv) with title "Workstream" subtitle (item 1 of argv)`, "-e", "end run", title, message)
	} else {
		cmd = exec.Command("notify-send", "--", "Workstream: "+title, message)
	}
	if err := cmd.Run(); err != nil {
		log.Printf("could not send a notification: %v", err)
	}
}
