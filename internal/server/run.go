package server

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mudler/agent-controller/internal/controller"
	"github.com/mudler/agent-controller/internal/files"
	"github.com/mudler/agent-controller/internal/scheme"
)

const (
	// tokenReload is how often the tokens Secret is read again at most.
	tokenReload    = 30 * time.Second
	shutdownPeriod = 15 * time.Second
	// sweepPeriod is how often expired run files are removed.
	sweepPeriod = 10 * time.Minute
)

// ServerConfig holds the server settings from flags.
type ServerConfig struct {
	Namespace        string
	LoginsNamespace  string
	HistoryNamespace string
	Listen           string
	TokensSecret     string
	HarnessVersions  string
	PublicURL        string
	// FilesDir holds the files that runs return. Empty turns them off.
	FilesDir      string
	FilesURL      string
	FilesMaxTotal int64
	FilesTTL      time.Duration
	// FilesAttachMax limits the bytes of run files in one MCP tool result.
	FilesAttachMax int64
}

// ParseServerFlags parses the flags of the server role.
func ParseServerFlags(args []string) (ServerConfig, error) {
	var cfg ServerConfig
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.Namespace, "namespace", "agents", "namespace of the agent objects and runs")
	fs.StringVar(&cfg.LoginsNamespace, "logins-namespace", "agent-logins", "namespace of the login Secrets")
	fs.StringVar(&cfg.HistoryNamespace, "history-namespace", DefaultHistoryNamespace, "namespace of the profile history ConfigMaps")
	fs.StringVar(&cfg.Listen, "listen", ":8080", "HTTP listen address")
	fs.StringVar(&cfg.TokensSecret, "tokens-secret", DefaultTokensSecret, "Secret in the agents namespace that holds tokens.json")
	fs.StringVar(&cfg.HarnessVersions, "harness-versions", "", "installed harness versions, as kind=version[,kind=version]")
	fs.StringVar(&cfg.PublicURL, "public-url", "", "address people use to open the pages, for the review links that MCP tools return")
	fs.StringVar(&cfg.FilesDir, "files-dir", "", "directory for the files that runs return; empty turns them off")
	fs.StringVar(&cfg.FilesURL, "files-url", "", "base address of the download links of run files (default: --public-url)")
	maxTotal := fs.String("files-max-total", "8Gi", "limit of the run files of all runs together")
	attachMax := fs.String("files-attach-max", "64Mi", "limit of the run files that one get_run_files call returns")
	fs.DurationVar(&cfg.FilesTTL, "files-ttl", 168*time.Hour, "how long the files of a run are kept")
	if err := fs.Parse(args); err != nil {
		return cfg, fmt.Errorf("parsing server flags: %w", err)
	}
	if _, err := controller.ParseHarnessVersions(cfg.HarnessVersions); err != nil {
		return cfg, err
	}
	if err := checkPublicURL(cfg.PublicURL); err != nil {
		return cfg, err
	}
	if err := checkAddress("--files-url", cfg.FilesURL); err != nil {
		return cfg, err
	}
	cfg.FilesURL = cmp.Or(cfg.FilesURL, cfg.PublicURL)
	var err error
	if cfg.FilesMaxTotal, err = parseSize("--files-max-total", *maxTotal); err != nil {
		return cfg, err
	}
	if cfg.FilesAttachMax, err = parseSize("--files-attach-max", *attachMax); err != nil {
		return cfg, err
	}
	if cfg.FilesTTL <= 0 {
		return cfg, errors.New("--files-ttl must be above zero")
	}
	if cfg.HistoryNamespace == cfg.Namespace {
		return cfg, errors.New("--history-namespace must differ from --namespace")
	}
	if cfg.LoginsNamespace == cfg.Namespace {
		return cfg, errors.New("--logins-namespace must differ from --namespace")
	}
	return cfg, nil
}

// parseSize reads the value of a size flag, which must be above zero.
func parseSize(flagName, value string) (int64, error) {
	q, err := resource.ParseQuantity(value)
	if err != nil || q.Value() <= 0 {
		return 0, fmt.Errorf("%s must be a size above zero, such as 8Gi: %q", flagName, value)
	}
	return q.Value(), nil
}

// openFiles opens the file store of the settings and sweeps it until ctx
// ends. It returns nil without a directory. The limits are kept in memory, so
// only one server process may use a directory.
func openFiles(ctx context.Context, cfg ServerConfig) (*files.Store, error) {
	if cfg.FilesDir == "" {
		return nil, nil
	}
	store, err := files.Open(cfg.FilesDir, cfg.FilesMaxTotal, cfg.FilesTTL)
	if err != nil {
		return nil, fmt.Errorf("opening --files-dir: %w", err)
	}
	if cfg.FilesURL == "" {
		log.Print("run files are listed without download links: set --files-url or --public-url")
	}
	go sweepEvery(ctx, store, sweepPeriod)
	return store, nil
}

// sweepEvery removes expired runs at once and then after each period, until
// ctx ends.
func sweepEvery(ctx context.Context, store *files.Store, period time.Duration) {
	tick := time.NewTicker(period)
	defer tick.Stop()
	for {
		if _, err := store.Sweep(); err != nil {
			log.Printf("removing expired run files: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// RunServer serves the API until ctx ends, then shuts down gracefully.
func RunServer(ctx context.Context, args []string) error {
	cfg, err := ParseServerFlags(args)
	if err != nil {
		return err
	}
	versions, err := controller.ParseHarnessVersions(cfg.HarnessVersions)
	if err != nil {
		return err
	}
	restCfg, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("loading kubeconfig: %w", err)
	}
	c, err := client.New(restCfg, client.Options{Scheme: scheme.New()})
	if err != nil {
		return fmt.Errorf("creating client: %w", err)
	}
	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return fmt.Errorf("creating clientset: %w", err)
	}

	store := &Store{
		C:                c,
		Namespace:        cfg.Namespace,
		LoginsNamespace:  cfg.LoginsNamespace,
		HistoryNamespace: cfg.HistoryNamespace,
		HarnessVersions:  versions,
		PublicURL:        cfg.PublicURL,
		FilesURL:         cfg.FilesURL,
		FilesAttachMax:   cfg.FilesAttachMax,
	}
	if store.Files, err = openFiles(ctx, cfg); err != nil {
		return err
	}
	tokens := NewSecretTokenStore(c, cfg.Namespace, cfg.TokensSecret, tokenReload)
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           NewHandler(store, tokens, NewKubeLogStreamer(cs)),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		return fmt.Errorf("serving: %w", err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownPeriod)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutting down: %w", err)
	}
	return nil
}
