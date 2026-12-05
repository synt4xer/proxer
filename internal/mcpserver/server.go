// Package mcpserver serves proxer's index, search, read, edit, and status
// operations over the Model Context Protocol.
package mcpserver

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/synt4xer/proxer/internal/config"
)

const defaultRefreshCooldown = 2 * time.Second

const (
	retrievalInstructions = `proxer indexes a local project and exposes eight retrieval tools: index, search, files, outline, read, batch_read, map, and status. Paths passed to read, batch_read, and outline are relative to the project root (absolute paths inside the root are accepted; paths outside are rejected). search auto-refreshes the index with a short cooldown.`

	fullInstructions = `proxer indexes a local project and exposes nine tools: index, search, files, outline, read, batch_read, map, edit, and status. Paths passed to read, batch_read, outline, and edit are relative to the project root (absolute paths inside the root are accepted; paths outside are rejected). search auto-refreshes the index with a short cooldown; edit updates the file atomically and reindexes it.`
)

type Options struct {
	IgnoredDirs      []string
	IndexSensitive   bool
	CustomExtensions map[string]config.FileKind
	CustomExactNames map[string]config.FileKind
	DBPath           string
	ReadOnly         bool
	InstallMode      string
	SkillDir         string
	ToolProfile      string
}

type Server struct {
	db               *sqlx.DB
	root             string
	dbPath           string
	ignoredDirs      []string
	indexSensitive   bool
	customExtensions map[string]config.FileKind
	customExactNames map[string]config.FileKind
	readOnly         bool
	installMode      string
	skillDir         string
	toolProfile      string
	noRefresh        bool
	refreshCooldown  time.Duration
	now              func() time.Time
	mu               sync.Mutex
	lastRefreshAt    time.Time
	mcp              *mcp.Server
}

// New builds the MCP server for a project root. The caller owns db and must
// keep it open until Run returns. ignoredDirs is the project's index skip list.
func New(db *sqlx.DB, root string, ignoredDirs []string) *Server {
	return NewWithOptions(db, root, Options{IgnoredDirs: ignoredDirs})
}

func NewWithOptions(db *sqlx.DB, root string, opts Options) *Server {
	profile := opts.ToolProfile
	if profile == "" {
		profile = config.ToolProfileRetrieval
	}
	instr := retrievalInstructions
	if profile == config.ToolProfileFull {
		instr = fullInstructions
	}

	// A harness spawns the server once, so the environment is read here rather
	// than per tool call. PROXER_NO_REFRESH=1 turns every search into a pure
	// read, which is the escape hatch for a caller that must not write.
	s := &Server{
		db:               db,
		root:             root,
		dbPath:           opts.DBPath,
		ignoredDirs:      opts.IgnoredDirs,
		indexSensitive:   opts.IndexSensitive,
		customExtensions: opts.CustomExtensions,
		customExactNames: opts.CustomExactNames,
		readOnly:         opts.ReadOnly,
		installMode:      opts.InstallMode,
		skillDir:         opts.SkillDir,
		toolProfile:      profile,
		noRefresh:        config.RefreshDisabled(),
		refreshCooldown:  defaultRefreshCooldown,
		now:              time.Now,
	}
	s.mcp = mcp.NewServer(
		&mcp.Implementation{Name: "proxer", Version: config.Version},
		&mcp.ServerOptions{Instructions: instr},
	)
	s.registerTools()
	return s
}

// Run serves the session on t until ctx is cancelled or the client disconnects.
// The shutdown caused by ctx cancellation is reported as a nil error.
func (s *Server) Run(ctx context.Context, t mcp.Transport) error {
	if err := s.mcp.Run(ctx, t); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}
