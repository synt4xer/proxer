package mcpserver

import (
	"context"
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
	Keyword    string `json:"keyword" jsonschema:"search terms (token prefix, AND-first with OR fallback)"`
	Limit      int    `json:"limit,omitempty" jsonschema:"max results, clamped 1..50 (default 5)"`
	Kind       string `json:"kind,omitempty" jsonschema:"filter: code, docs, or all (default all)"`
	MaxPerFile int    `json:"max_per_file,omitempty" jsonschema:"max non-overlapping chunks per file, clamped 1..5 (default 1)"`
}

type readInput struct {
	Filepath string `json:"filepath" jsonschema:"root-relative path (or absolute path inside root)"`
	Start    int    `json:"start,omitempty" jsonschema:"first line, inclusive (default 1)"`
	End      int    `json:"end,omitempty" jsonschema:"last line, inclusive (default 60)"`
	Numbered bool   `json:"numbered,omitempty" jsonschema:"prefix lines with 1-based line numbers (default false)"`
}

type editInput struct {
	Filepath   string `json:"filepath" jsonschema:"root-relative path (or absolute path inside root)"`
	Start      int    `json:"start,omitempty" jsonschema:"first line to replace, inclusive (range mode)"`
	End        int    `json:"end,omitempty" jsonschema:"last line to replace, inclusive (range mode)"`
	OldContent string `json:"old_content,omitempty" jsonschema:"exact text block to replace (anchor mode)"`
	Occurrence int    `json:"occurrence,omitempty" jsonschema:"1-based match index for old_content (0 requires unique match)"`
	Content    string `json:"content" jsonschema:"replacement text"`
	Hash       string `json:"hash,omitempty" jsonschema:"optional SHA-256 hash guard from search or read"`
}

type statusInput struct {
	Vacuum bool `json:"vacuum,omitempty" jsonschema:"run FTS5 optimize, VACUUM, and WAL checkpoint"`
}

func (s *Server) registerTools() {
	s.addIndexTool()
	s.addSearchTool()
	s.addReadTool()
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
		})
		if err != nil {
			return nil, domain.SearchResponse{}, err
		}
		if !noRefresh {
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

func (s *Server) addReadTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "read",
		Description: "Read an inclusive line range from a root-relative file (capped at 64 KB / 4096 chars per line; returns content and full-file SHA-256 hash).",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in readInput) (*mcp.CallToolResult, domain.ReadResultJSON, error) {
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

func (s *Server) addEditTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "edit",
		Description: "Atomically replace a line range (start/end) or exact block (old_content/occurrence) in a file using an optional SHA-256 hash guard, then reindex it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in editInput) (*mcp.CallToolResult, domain.EditResultJSON, error) {
		result, err := tools.PerformEditWithOptions(ctx, s.db, s.root, in.Filepath, in.Start, in.End, in.Content, in.Hash, tools.EditOptions{
			IgnoredDirs:      s.ignoredDirs,
			IndexSensitive:   s.indexSensitive,
			CustomExtensions: s.customExtensions,
			CustomExactNames: s.customExactNames,
			OldContent:       in.OldContent,
			Occurrence:       in.Occurrence,
			HasRange:         in.Start != 0 || in.End != 0,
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
