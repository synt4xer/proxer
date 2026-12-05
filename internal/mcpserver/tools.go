package mcpserver

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
	"github.com/synt4xer/proxer/internal/tools"
)

type indexInput struct{}

type searchInput struct {
	Keyword    string `json:"keyword" jsonschema:"search terms or pattern"`
	Limit      int    `json:"limit,omitempty" jsonschema:"max results, clamped 1..50 (default 5)"`
	Kind       string `json:"kind,omitempty" jsonschema:"filter: code, test, docs, or all (default all)"`
	MaxPerFile int    `json:"max_per_file,omitempty" jsonschema:"max non-overlapping chunks per file, clamped 1..5 (default 1)"`
	Path       string `json:"path,omitempty" jsonschema:"root-relative path prefix"`
	Glob       string `json:"glob,omitempty" jsonschema:"path/basename glob (supports **)"`
	Lang       string `json:"lang,omitempty" jsonschema:"language filter (e.g. go, ts, python)"`
	Mode       string `json:"mode,omitempty" jsonschema:"search mode: fts, literal, or regex (default fts)"`
	IgnoreCase bool   `json:"ignore_case,omitempty" jsonschema:"case-insensitive matching for literal/regex"`
}

type readInput struct {
	Filepath string `json:"filepath" jsonschema:"root-relative path (or absolute path inside root)"`
	Start    int    `json:"start,omitempty" jsonschema:"first line, inclusive (default 1)"`
	End      int    `json:"end,omitempty" jsonschema:"last line, inclusive (default 60)"`
	Numbered bool   `json:"numbered,omitempty" jsonschema:"prefix lines with 1-based line numbers (default false)"`
	Symbol   string `json:"symbol,omitempty" jsonschema:"bare or qualified symbol name (mutually exclusive with start/end)"`
}

type outlineInput struct {
	Filepath string `json:"filepath" jsonschema:"root-relative path (or absolute path inside root)"`
}

type editInput struct {
	Filepath   string            `json:"filepath" jsonschema:"file path"`
	Start      int               `json:"start,omitempty" jsonschema:"start line, inclusive (requires hash)"`
	End        int               `json:"end,omitempty" jsonschema:"end line, inclusive (requires hash)"`
	OldContent string            `json:"old_content,omitempty" jsonschema:"exact block to replace"`
	Occurrence int               `json:"occurrence,omitempty" jsonschema:"1-based match index (0=unique)"`
	Content    string            `json:"content,omitempty" jsonschema:"replacement text"`
	Edits      []domain.EditItem `json:"edits,omitempty" jsonschema:"atomic list of {old, new, occurrence?} edits"`
	Hash       string            `json:"hash,omitempty" jsonschema:"SHA-256 hash guard (required for start/end)"`
}

type statusInput struct {
	Vacuum bool `json:"vacuum,omitempty" jsonschema:"run FTS5 optimize, VACUUM, and WAL checkpoint"`
}

type filesInput struct {
	Path     string `json:"path,omitempty" jsonschema:"root-relative path prefix"`
	Glob     string `json:"glob,omitempty" jsonschema:"path/basename glob (supports **)"`
	Lang     string `json:"lang,omitempty" jsonschema:"language filter"`
	Kind     string `json:"kind,omitempty" jsonschema:"filter: code, test, docs, or all"`
	MaxDepth int    `json:"max_depth,omitempty" jsonschema:"max directory depth (0 unlimited)"`
	Limit    int    `json:"limit,omitempty" jsonschema:"max paths (default 100)"`
}

type batchReadInput struct {
	Targets []domain.BatchReadTarget `json:"targets" jsonschema:"ordered list of file ranges or symbols to read"`
}

type mapInput struct {
	Path     string `json:"path,omitempty" jsonschema:"root-relative path prefix"`
	Glob     string `json:"glob,omitempty" jsonschema:"path/basename glob (supports **)"`
	Lang     string `json:"lang,omitempty" jsonschema:"language filter"`
	MaxBytes int    `json:"max_bytes,omitempty" jsonschema:"max JSON payload bytes, clamped to 16384 (default 4096)"`
	MaxDepth int    `json:"max_depth,omitempty" jsonschema:"max directory depth (0 unlimited)"`
}

func (s *Server) registerTools() {
	s.addIndexTool()
	s.addSearchTool()
	s.addFilesTool()
	s.addOutlineTool()
	s.addReadTool()
	s.addBatchReadTool()
	s.addMapTool()
	if s.toolProfile == config.ToolProfileFull {
		s.addEditTool()
	}
	s.addStatusTool()
}

func (s *Server) addIndexTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "index",
		Description: "Incrementally scan and index the project root (search refreshes automatically).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ indexInput) (*mcp.CallToolResult, domain.IndexResponse, error) {
		refreshed, err := indexer.IndexProjectWithOptions(s.db, s.root, indexer.IndexOptions{
			IgnoredDirs:      s.ignoredDirs,
			IndexSensitive:   s.indexSensitive,
			CustomExtensions: s.customExtensions,
			CustomExactNames: s.customExactNames,
		})
		if err != nil {
			return nil, domain.IndexResponse{}, err
		}
		hadChunkChanges := refreshed.Added > 0 || refreshed.Changed > 0 || refreshed.Removed > 0
		var maint database.MaintainResult
		var dbSize int64
		if s.dbPath != "" {
			maint, err = database.Maintain(s.db, s.dbPath, database.MaintainOptions{
				HadDiff: hadChunkChanges,
			})
			if err != nil {
				return nil, domain.IndexResponse{}, err
			}
			if info, statErr := os.Stat(s.dbPath); statErr == nil {
				dbSize = info.Size()
			}
		}
		return nil, domain.IndexResponse{
			Status:         "indexed_successfully",
			Refreshed:      refreshed.ToSummary(),
			DBSizeBytes:    dbSize,
			IndexSensitive: s.indexSensitive,
			PurgePending:   maint.PurgePending,
			Warning:        maint.Warning,
		}, nil
	})
}

func (s *Server) addSearchTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "search",
		Description: "Search the FTS5 index (AND-first, OR fallback; camelCase/path matching; auto-refreshes with cooldown; returns bounded chunks, snippets, and file hashes).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, domain.SearchResponse, error) {
		noRefresh := s.shouldSkipRefresh()
		response, err := tools.PerformSearch(s.db, s.root, in.Keyword, tools.SearchOptions{
			Ctx:              ctx,
			NoRefresh:        noRefresh,
			ReadOnly:         s.readOnly,
			IgnoredDirs:      s.ignoredDirs,
			IndexSensitive:   s.indexSensitive,
			CustomExtensions: s.customExtensions,
			CustomExactNames: s.customExactNames,
			Limit:            in.Limit,
			Kind:             in.Kind,
			MaxPerFile:       in.MaxPerFile,
			PathPrefix:       in.Path,
			Glob:             in.Glob,
			Lang:             in.Lang,
			Mode:             in.Mode,
			IgnoreCase:       in.IgnoreCase,
		})
		if err != nil {
			return nil, domain.SearchResponse{}, err
		}
		if !noRefresh && (in.Mode == "" || in.Mode == "fts") {
			s.recordRefresh()
		}
		if response.Results == nil {
			response.Results = []domain.SearchResultJSON{}
		}
		return nil, response, nil
	})
}

func (s *Server) shouldSkipRefresh() bool {
	if s.noRefresh {
		return true
	}
	if s.refreshCooldown <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.lastRefreshAt.IsZero() && s.now().Sub(s.lastRefreshAt) < s.refreshCooldown
}

func (s *Server) recordRefresh() {
	s.mu.Lock()
	s.lastRefreshAt = s.now()
	s.mu.Unlock()
}

func (s *Server) invalidateRefresh() {
	s.mu.Lock()
	s.lastRefreshAt = time.Time{}
	s.mu.Unlock()
}

func (s *Server) addFilesTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "files",
		Description: "List eligible project files sorted by path (respects .gitignore; bounded to limit and 32 KB).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in filesInput) (*mcp.CallToolResult, domain.FilesResponse, error) {
		resp, err := tools.PerformFiles(s.root, tools.FilesOptions{
			Ctx:              ctx,
			ReadOnly:         s.readOnly,
			IgnoredDirs:      s.ignoredDirs,
			IndexSensitive:   s.indexSensitive,
			CustomExtensions: s.customExtensions,
			CustomExactNames: s.customExactNames,
			PathPrefix:       in.Path,
			Glob:             in.Glob,
			Lang:             in.Lang,
			Kind:             in.Kind,
			MaxDepth:         in.MaxDepth,
			Limit:            in.Limit,
		})
		if err != nil {
			return nil, domain.FilesResponse{}, err
		}
		if resp.Files == nil {
			resp.Files = []string{}
		}
		return nil, resp, nil
	})
}

func (s *Server) addOutlineTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "outline",
		Description: "Extract structural symbols and name_line/name_column LSP handoff hints from a file (capped at 64 KB).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in outlineInput) (*mcp.CallToolResult, domain.OutlineResultJSON, error) {
		res, err := tools.PerformOutline(s.root, in.Filepath)
		if err != nil {
			return nil, domain.OutlineResultJSON{}, err
		}
		return nil, res, nil
	})
}

func (s *Server) addReadTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "read",
		Description: "Read an inclusive line range or named symbol from a root-relative file (capped at 64 KB / 4096 chars per line; returns content and full-file SHA-256 hash).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in readInput) (*mcp.CallToolResult, domain.ReadResultJSON, error) {
		if in.Symbol != "" {
			if in.Start != 0 || in.End != 0 {
				return nil, domain.ReadResultJSON{}, errors.New("symbol cannot be combined with start or end")
			}
			result, err := tools.PerformReadSymbol(s.root, in.Filepath, in.Symbol, tools.ReadOptions{
				Numbered: in.Numbered,
			})
			if err != nil {
				return nil, domain.ReadResultJSON{}, err
			}
			return nil, result, nil
		}

		start, end := in.Start, in.End
		if start <= 0 {
			start = 1
		}
		if end <= 0 {
			end = 60
		}

		result, err := tools.PerformReadWithOptions(s.root, in.Filepath, start, end, tools.ReadOptions{
			Numbered: in.Numbered,
		})
		if err != nil {
			return nil, domain.ReadResultJSON{}, err
		}
		return nil, result, nil
	})
}

func (s *Server) addBatchReadTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "batch_read",
		Description: "Read multiple file ranges or symbols under one shared 64 KB budget, listing omitted targets when capped.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in batchReadInput) (*mcp.CallToolResult, domain.BatchReadResultJSON, error) {
		res, err := tools.PerformBatchRead(s.root, in.Targets)
		if err != nil {
			return nil, domain.BatchReadResultJSON{}, err
		}
		return nil, res, nil
	})
}

func (s *Server) addMapTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "map",
		Description: "Build a token-budgeted polyglot repository map of ranked files and top-level symbol signatures.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mapInput) (*mcp.CallToolResult, domain.MapResultJSON, error) {
		res, err := tools.PerformMap(s.root, tools.MapOptions{
			Ctx:              ctx,
			IgnoredDirs:      s.ignoredDirs,
			IndexSensitive:   s.indexSensitive,
			CustomExtensions: s.customExtensions,
			CustomExactNames: s.customExactNames,
			PathPrefix:       in.Path,
			Glob:             in.Glob,
			Lang:             in.Lang,
			MaxBytes:         in.MaxBytes,
			MaxDepth:         in.MaxDepth,
		})
		if err != nil {
			return nil, domain.MapResultJSON{}, err
		}
		return nil, res, nil
	})
}

func (s *Server) addEditTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "edit",
		Description: "Atomically replace a line range (start/end, requires SHA-256 hash), exact block (old_content), or multiple blocks (edits) in a file, then reindex.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in editInput) (*mcp.CallToolResult, domain.EditResultJSON, error) {
		result, err := tools.PerformEditWithOptions(ctx, s.db, s.root, in.Filepath, in.Start, in.End, in.Content, in.Hash, tools.EditOptions{
			IgnoredDirs:      s.ignoredDirs,
			IndexSensitive:   s.indexSensitive,
			CustomExtensions: s.customExtensions,
			CustomExactNames: s.customExactNames,
			OldContent:       in.OldContent,
			Occurrence:       in.Occurrence,
			HasRange:         in.Start != 0 || in.End != 0,
			Edits:            in.Edits,
		})
		if err != nil {
			return nil, domain.EditResultJSON{}, err
		}
		s.invalidateRefresh()
		return nil, result, nil
	})
}

func (s *Server) addStatusTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "status",
		Description: "Inspect index metadata, database size, file permissions, and maintenance state.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in statusInput) (*mcp.CallToolResult, domain.StatusResponse, error) {
		res, err := tools.PerformStatus(s.db, s.root, tools.StatusOptions{
			DBPath:         s.dbPath,
			IndexSensitive: s.indexSensitive,
			ReadOnly:       s.readOnly,
			Vacuum:         in.Vacuum,
			InstallMode:    s.installMode,
			SkillDir:       s.skillDir,
		})
		if err != nil {
			return nil, domain.StatusResponse{}, err
		}
		return nil, res, nil
	})
}
