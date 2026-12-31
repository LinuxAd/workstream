// Workstream builds and runs agentic workflows with human handoffs.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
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
	"slices"
	"syscall"
	"time"

	"github.com/LinuxAd/workstream/internal/cli"
	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/library"
	"github.com/LinuxAd/workstream/internal/server"
	"github.com/LinuxAd/workstream/internal/telemetry"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/web"
)

const usage = `Workstream runs agentic workflows with human handoffs.

Usage:
  workstream [--port 4400] [--no-open] [--lan]   start the app
  workstream validate <file>...                  check workflow files

--lan also accepts browsers on your local network, such as your phone's, with
a password. Traffic is unencrypted; use it only on a network you trust.

With the app running, from a terminal:
  workstream runs [--needs-you] [--json]
  workstream show <run> [--json]
  workstream start <source>/<workflow> [--repo path] [--harness name] [--input k=v]...
  workstream approve <run> <step> [message]
  workstream revise <run> <step> <message>
  workstream answer <run> <step> <message>
  workstream cancel <run>

A <run> is its id, or the start or end of it that no other run shares.
Data is kept in ~/.workstream, or $WORKSTREAM_HOME if set. The commands
talk to http://127.0.0.1:4400, or $WORKSTREAM_URL if set.
`

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) > 1 && os.Args[1] == "validate" {
		os.Exit(validate(os.Args[2:]))
	}
	if len(os.Args) > 1 && slices.Contains(cli.Commands, os.Args[1]) {
		os.Exit(command(os.Args[1:]))
	}
	if len(os.Args) == 4 && os.Args[1] == "watch-step" {
		if err := engine.WatchStep(os.Stdout, os.Args[2], os.Args[3], baseURL()); err != nil {
			log.Fatal(err)
		}
		return
	}
	port, noOpen, lan := startFlags(flag.CommandLine)
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	if flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := serve(*port, !*noOpen, *lan); err != nil {
		log.Fatal(err)
	}
}

func startFlags(f *flag.FlagSet) (port *int, noOpen, lan *bool) {
	return f.Int("port", 4400, "port to listen on"),
		f.Bool("no-open", false, "do not open a browser"),
		f.Bool("lan", false, "allow password-protected access from the network")
}

// baseURL is where the terminal commands expect the app to be.
func baseURL() string {
	if base := os.Getenv("WORKSTREAM_URL"); base != "" {
		return base
	}
	return "http://127.0.0.1:4400"
}

// command runs one terminal command against a running app. Wrong use exits 2,
// and any other failure prints one line and exits 1.
func command(args []string) int {
	err := cli.Run(args, os.Stdout, baseURL())
	var usageErr cli.UsageError
	switch {
	case errors.As(err, &usageErr):
		fmt.Fprintln(os.Stderr, err)
		return 2
	case err != nil:
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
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

func networkPassword(configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	password := make([]byte, 24)
	if _, err := rand.Read(password); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(password), nil
}

func serve(port int, open, lan bool) error {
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
	address := "127.0.0.1"
	var lanHosts []string
	var lanPassword string
	if lan {
		addrs, err := net.InterfaceAddrs()
		if err != nil {
			return err
		}
		for _, addr := range addrs {
			ip, _, err := net.ParseCIDR(addr.String())
			if err == nil && ip.To4() != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
				lanHosts = append(lanHosts, ip.String())
			}
		}
		lanPassword, err = networkPassword(cfg.Get().LANPassword)
		if err != nil {
			return err
		}
		address = "0.0.0.0"
	}
	// Listen before loading runs, so that a second copy stops here and does
	// not mark the first copy's runs as interrupted.
	l, err := net.Listen("tcp", fmt.Sprintf("%s:%d", address, port))
	url := fmt.Sprintf("http://localhost:%d", port)
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("port %d is in use. Workstream may already be running at %s, or choose another with --port", port, url)
	} else if err != nil {
		return err
	}
	defer l.Close()

	metrics := telemetry.Open(cfg.Home, cfg.Get().Telemetry)
	defer metrics.Close()
	s := &server.Server{Config: cfg, Library: &library.Library{Config: cfg}, Hub: server.NewHub(), Dist: dist, Port: port, Telemetry: metrics, LANHosts: lanHosts, LANPassword: lanPassword, MetricsToken: cfg.Get().MetricsToken}
	s.Engine, err = engine.New(engine.Options{
		Dir:          filepath.Join(cfg.Home, "runs"),
		Home:         cfg.Home,
		Harness:      s.Harness,
		ResolveAgent: s.ResolveAgent,
		DecisionAgent: func() (string, string) {
			c := cfg.Get()
			return c.DecisionHarness, c.DecisionModel
		},
		Ladder: func() []engine.AgentChoice {
			var out []engine.AgentChoice
			for _, r := range cfg.Get().Ladder {
				out = append(out, engine.AgentChoice{Harness: r.Harness, Model: r.Model})
			}
			return out
		},
		MaxParallel:     func() int { return cfg.Get().MaxParallel },
		OnUpdate:        s.Hub.Publish,
		Telemetry:       metrics,
		IsFree:          s.IsFree,
		MaxParallelFree: func() int { return cfg.Get().MaxParallelFree },
		Notify: func(run engine.Summary, message string) {
			if cfg.Get().Notifications {
				notify(run.Title, message)
			}
		},
		Workflow:   s.LibraryWorkflow,
		StartChild: s.StartChild,
		WatchRun:   s.WatchRun,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s.StartScheduler(ctx)
	srv := &http.Server{Handler: s.Handler(), BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		stop() // a second Ctrl-C quits at once
		timeout, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(timeout)
	}()
	log.Printf("Workstream is running at %s", url)
	if lan {
		for _, host := range lanHosts {
			log.Printf("Network access: http://%s:%d", host, port)
		}
		if len(lanHosts) == 0 {
			log.Print("No network IPv4 addresses found; restart Workstream after connecting")
		}
		if cfg.Get().LANPassword == "" {
			log.Printf("Network login: user workstream, password %s", lanPassword)
		} else {
			log.Print("Network login: user workstream, password from config.yaml")
		}
		log.Print("Network access is unencrypted; use only on a network you trust")
	}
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
