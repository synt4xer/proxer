package main

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/jmoiron/sqlx"
	"github.com/spf13/cobra"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/indexer"
	"github.com/synt4xer/proxer/internal/tools"
)

const (
	manageDBAnnotation = "ownDB"
	skipDBAnnotation   = "noDB"
)

type cliState struct {
	root        string
	dbPath      string
	installMode string
	skillDir    string
	cfg         config.ProjectConfig
	db          *sqlx.DB
	readOnly    bool
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	state := &cliState{}
	defer func() {
		if state.db != nil {
			state.db.Close()
		}
	}()

	rootCmd := newRootCommand(state)
	rootCmd.SetArgs(args)
	rootCmd.SetIn(stdin)
	rootCmd.SetOut(stdout)
	rootCmd.SetErr(stderr)

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func newRootCommand(state *cliState) *cobra.Command {
	rootCmd := &cobra.Command{
		Use:     "proxer",
		Short:   "Project Indexer - Local codebase retriever and editor for AI Agents",
		Version: config.Version,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			rootFlag, err := cmd.Flags().GetString("root")
			if err != nil {
				return fmt.Errorf("failed to read the root flag: %w", err)
			}

			state.root, err = config.ResolveRoot(rootFlag)
			if err != nil {
				return fmt.Errorf("failed to resolve the project root: %w", err)
			}

			state.cfg, err = config.LoadProjectConfig(state.root)
			if err != nil {
				return fmt.Errorf("failed to load the project config: %w", err)
			}

			if cmd.Annotations[skipDBAnnotation] == "true" {
				return nil
			}

			dbFlag, err := cmd.Flags().GetString("db")
			if err != nil {
				return fmt.Errorf("failed to read the db flag: %w", err)
			}

			loc, err := config.ResolveDBPath(state.root, dbFlag, cmd.Name() == "mcp")
			if err != nil {
				return fmt.Errorf("failed to resolve database path: %w", err)
			}
			state.dbPath = loc.DBPath
			state.installMode = string(loc.Mode)
			state.skillDir = loc.SkillDir
			if cmd.Annotations[manageDBAnnotation] == "true" {
				return nil
			}

			state.db, err = database.Open(state.dbPath, database.OpenOptions{
				Chunking:       indexer.Chunking(),
				IndexSensitive: state.cfg.IndexSensitive,
			})
			if err != nil {
				if database.IsReadOnlyError(err) && (cmd.Name() == "search" || cmd.Name() == "status" || cmd.Name() == "doctor") && database.IsReadableFile(state.dbPath) {
					roDB, roErr := database.OpenReadOnly(state.dbPath, indexer.Chunking())
					if roErr == nil {
						state.db = roDB
						state.readOnly = true
						return nil
					}
				}
				return fmt.Errorf("failed to initialize DB: %w", err)
			}
			return nil
		},
	}
	rootCmd.PersistentFlags().String("root", "", "Project root to index and search (default: $"+config.RootEnvVar+", then the current directory)")
	rootCmd.PersistentFlags().String("db", "", "Explicit path to the index database (default: $"+config.DBEnvVar+", then install-mode routing)")

	indexCmd := &cobra.Command{
		Use:   "index",
		Short: "Scan and index the local directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			refreshed, err := indexer.IndexProjectWithOptions(state.db, state.root, indexer.IndexOptions{
				IgnoredDirs:      state.cfg.IgnoredDirs,
				IndexSensitive:   state.cfg.IndexSensitive,
				CustomExtensions: state.cfg.Extensions,
				CustomExactNames: state.cfg.ExactNames,
			})
			if err != nil {
				return fmt.Errorf("indexing failed: %w", err)
			}
			hadChunkChanges := refreshed.Added > 0 || refreshed.Changed > 0 || refreshed.Removed > 0
			maint, err := database.Maintain(state.db, state.dbPath, database.MaintainOptions{
				HadDiff: hadChunkChanges,
			})
			if err != nil {
				return fmt.Errorf("indexing succeeded, but maintenance failed: %w", err)
			}
			var dbSize int64
			if info, statErr := os.Stat(state.dbPath); statErr == nil {
				dbSize = info.Size()
			}
			return writeJSON(cmd.OutOrStdout(), domain.IndexResponse{
				Status:         "indexed_successfully",
				Refreshed:      refreshed.ToSummary(),
				DBSizeBytes:    dbSize,
				IndexSensitive: state.cfg.IndexSensitive,
				PurgePending:   maint.PurgePending,
				Warning:        maint.Warning,
			})
		},
	}

	var keyword string
	var limit int
	var kind string
	var maxPerFile int
	var noRefresh bool
	var pathPrefix string
	var globPattern string
	var lang string
	var mode string
	var ignoreCase bool
	searchCmd := &cobra.Command{
		Use:   "search",
		Short: "Search codebase using keyword",
		RunE: func(cmd *cobra.Command, args []string) error {
			if keyword == "" {
				return errors.New("search keyword cannot be empty")
			}

			result, err := tools.PerformSearch(state.db, state.root, keyword, tools.SearchOptions{
				Ctx:              cmd.Context(),
				NoRefresh:        noRefresh || config.RefreshDisabled(),
				ReadOnly:         state.readOnly,
				IgnoredDirs:      state.cfg.IgnoredDirs,
				IndexSensitive:   state.cfg.IndexSensitive,
				CustomExtensions: state.cfg.Extensions,
				CustomExactNames: state.cfg.ExactNames,
				Limit:            limit,
				Kind:             kind,
				MaxPerFile:       maxPerFile,
				PathPrefix:       pathPrefix,
				Glob:             globPattern,
				Lang:             lang,
				Mode:             mode,
				IgnoreCase:       ignoreCase,
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	searchCmd.Flags().StringVarP(&keyword, "keyword", "k", "", "Keyword for search (required)")
	searchCmd.Flags().IntVarP(&limit, "limit", "n", 5, "Maximum number of results to return (1 to 50)")
	searchCmd.Flags().StringVar(&kind, "kind", "all", "Which files to search: code, test, docs, or all (all orders code before test before docs before assets)")
	searchCmd.Flags().IntVar(&maxPerFile, "max-per-file", 1, "Maximum non-overlapping chunks returned per file (1 to 5)")
	searchCmd.Flags().StringVar(&pathPrefix, "path", "", "Restrict matches to a root-relative directory or file prefix")
	searchCmd.Flags().StringVar(&globPattern, "glob", "", "Restrict matches by path or basename glob (supports **)")
	searchCmd.Flags().StringVar(&lang, "lang", "", "Restrict matches to a canonical language or alias (e.g. go, ts, python)")
	searchCmd.Flags().StringVar(&mode, "mode", "fts", "Search mode: fts, literal, or regex")
	searchCmd.Flags().BoolVarP(&ignoreCase, "ignore-case", "i", false, "Case-insensitive matching for literal and regex modes")
	searchCmd.Flags().BoolVar(&noRefresh, "no-refresh", false, "Query the index as it stands instead of bringing it up to date first (also PROXER_NO_REFRESH=1)")
	searchCmd.MarkFlagRequired("keyword")

	var filepathFlag string
	var startLine, endLine int
	var numbered bool
	var readSymbol string
	readCmd := &cobra.Command{
		Use:   "read",
		Short: "Read specific lines or a symbol from a file",
		Annotations: map[string]string{
			skipDBAnnotation: "true",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if filepathFlag == "" {
				return errors.New("filepath cannot be empty")
			}
			if cmd.Flags().Changed("symbol") {
				if cmd.Flags().Changed("start") || cmd.Flags().Changed("end") {
					return errors.New("--symbol cannot be combined with --start or --end")
				}
				result, err := tools.PerformReadSymbol(state.root, filepathFlag, readSymbol, tools.ReadOptions{
					Numbered: numbered,
				})
				if err != nil {
					return err
				}
				return writeJSON(cmd.OutOrStdout(), result)
			}

			result, err := tools.PerformReadWithOptions(state.root, filepathFlag, startLine, endLine, tools.ReadOptions{
				Numbered: numbered,
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	readCmd.Flags().StringVarP(&filepathFlag, "filepath", "f", "", "Path to the file (required)")
	readCmd.Flags().IntVarP(&startLine, "start", "s", 1, "Start line")
	readCmd.Flags().IntVarP(&endLine, "end", "e", 60, "End line")
	readCmd.Flags().BoolVarP(&numbered, "numbered", "n", false, "Prefix each line with its 1-based line number and a tab")
	readCmd.Flags().StringVar(&readSymbol, "symbol", "", "Bare or qualified symbol name to read (mutually exclusive with --start/--end)")
	readCmd.MarkFlagRequired("filepath")

	var outlineFilepath string
	outlineCmd := &cobra.Command{
		Use:   "outline",
		Short: "Extract structural symbol outline from a file",
		Annotations: map[string]string{
			skipDBAnnotation: "true",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if outlineFilepath == "" {
				return errors.New("filepath cannot be empty")
			}
			result, err := tools.PerformOutline(state.root, outlineFilepath)
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	outlineCmd.Flags().StringVarP(&outlineFilepath, "filepath", "f", "", "Path to the file (required)")
	outlineCmd.MarkFlagRequired("filepath")

	var editFilepath string
	var editStart, editEnd int
	var editHash string
	var editOld string
	var editOccurrence int
	var editEdits string
	var editEditsFile string
	editCmd := &cobra.Command{
		Use:   "edit",
		Short: "Replace specific lines, an anchor block, or multiple anchor blocks in a file",
		RunE: func(cmd *cobra.Command, args []string) error {
			if editFilepath == "" {
				return errors.New("filepath cannot be empty")
			}
			if editEdits != "" && editEditsFile != "" {
				return errors.New("cannot combine --edits with --edits-file")
			}

			hasRange := cmd.Flags().Changed("start") || cmd.Flags().Changed("end")
			hasEdits := editEdits != "" || editEditsFile != ""

			var newContent string
			var edits []domain.EditItem
			if hasEdits {
				if editOld != "" || hasRange || cmd.Flags().Changed("occurrence") {
					return errors.New("cannot combine --edits/--edits-file with --old, --start/--end, or --occurrence")
				}
				var rawEdits []byte
				var err error
				switch {
				case editEdits == "-":
					rawEdits, err = io.ReadAll(cmd.InOrStdin())
					if err != nil {
						return fmt.Errorf("failed to read --edits JSON from stdin: %w", err)
					}
				case editEdits != "":
					rawEdits = []byte(editEdits)
				default:
					rawEdits, err = os.ReadFile(editEditsFile)
					if err != nil {
						return fmt.Errorf("failed to read --edits-file %q: %w", editEditsFile, err)
					}
				}
				if err := json.Unmarshal(rawEdits, &edits, json.RejectUnknownMembers(true)); err != nil {
					return fmt.Errorf("invalid --edits JSON: %w", err)
				}
				if len(edits) == 0 {
					return errors.New("--edits array cannot be empty")
				}
			} else {
				newContentBytes, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return fmt.Errorf("failed to read new content from stdin: %w", err)
				}
				newContent = string(newContentBytes)
			}

			result, err := tools.PerformEditWithOptions(cmd.Context(), state.db, state.root, editFilepath, editStart, editEnd, newContent, editHash, tools.EditOptions{
				IgnoredDirs:      state.cfg.IgnoredDirs,
				IndexSensitive:   state.cfg.IndexSensitive,
				CustomExtensions: state.cfg.Extensions,
				CustomExactNames: state.cfg.ExactNames,
				OldContent:       editOld,
				Occurrence:       editOccurrence,
				HasRange:         hasRange,
				Edits:            edits,
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	editCmd.Flags().StringVarP(&editFilepath, "filepath", "f", "", "Path to file")
	editCmd.Flags().IntVarP(&editStart, "start", "s", 1, "Start line to replace (requires --hash)")
	editCmd.Flags().IntVarP(&editEnd, "end", "e", 1, "End line to replace (requires --hash)")
	editCmd.Flags().StringVar(&editOld, "old", "", "Exact text block to replace (anchor mode; mutually exclusive with --start/--end)")
	editCmd.Flags().IntVar(&editOccurrence, "occurrence", 0, "1-based occurrence index when --old matches multiple times (default 0 requires a unique match)")
	editCmd.Flags().StringVar(&editEdits, "edits", "", "JSON array of {old, new, occurrence?} edits, or '-' to read from STDIN")
	editCmd.Flags().StringVar(&editEditsFile, "edits-file", "", "Path to JSON file containing an array of {old, new, occurrence?} edits")
	editCmd.MarkFlagRequired("filepath")
	editCmd.Flags().StringVar(&editHash, "hash", "", "SHA-256 hash guard from search or read (required for --start/--end, optional for --old/--edits)")

	var statusVacuum bool
	var statusPrune bool
	statusCmd := &cobra.Command{
		Use:     "status",
		Aliases: []string{"doctor"},
		Short:   "Inspect index metadata, size, permissions, and maintenance state",
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := tools.PerformStatus(state.db, state.root, tools.StatusOptions{
				DBPath:         state.dbPath,
				IndexSensitive: state.cfg.IndexSensitive,
				ReadOnly:       state.readOnly,
				Vacuum:         statusVacuum,
				Prune:          statusPrune,
				InstallMode:    state.installMode,
				SkillDir:       state.skillDir,
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	statusCmd.Flags().BoolVar(&statusVacuum, "vacuum", false, "Run FTS5 optimize, VACUUM, and WAL checkpoint on the database")
	statusCmd.Flags().BoolVar(&statusPrune, "prune", false, "Delete orphaned harness databases whose recorded project root no longer exists")

	var filesPath string
	var filesGlob string
	var filesLang string
	var filesKind string
	var filesMaxDepth int
	var filesLimit int
	filesCmd := &cobra.Command{
		Use:   "files",
		Short: "Discover eligible project files under root",
		Annotations: map[string]string{
			skipDBAnnotation: "true",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := tools.PerformFiles(state.root, tools.FilesOptions{
				Ctx:              cmd.Context(),
				ReadOnly:         state.readOnly,
				IgnoredDirs:      state.cfg.IgnoredDirs,
				IndexSensitive:   state.cfg.IndexSensitive,
				CustomExtensions: state.cfg.Extensions,
				CustomExactNames: state.cfg.ExactNames,
				PathPrefix:       filesPath,
				Glob:             filesGlob,
				Lang:             filesLang,
				Kind:             filesKind,
				MaxDepth:         filesMaxDepth,
				Limit:            filesLimit,
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	filesCmd.Flags().StringVar(&filesPath, "path", "", "Restrict files to a root-relative directory or file prefix")
	filesCmd.Flags().StringVar(&filesGlob, "glob", "", "Restrict files by path or basename glob (supports **)")
	filesCmd.Flags().StringVar(&filesLang, "lang", "", "Restrict files to a canonical language or alias (e.g. go, ts, python)")
	filesCmd.Flags().StringVar(&filesKind, "kind", "all", "Filter by kind: code, test, docs, or all")
	filesCmd.Flags().IntVar(&filesMaxDepth, "max-depth", 0, "Maximum directory depth (0 for unlimited)")
	filesCmd.Flags().IntVarP(&filesLimit, "limit", "n", 100, "Maximum number of file paths to return (1 to 1000)")

	var targetsFile string
	batchReadCmd := &cobra.Command{
		Use:   "batch-read",
		Short: "Read multiple file ranges or symbols under a shared 64 KB budget",
		Annotations: map[string]string{
			skipDBAnnotation: "true",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var raw []byte
			var err error
			if targetsFile != "" && targetsFile != "-" {
				raw, err = os.ReadFile(targetsFile)
				if err != nil {
					return fmt.Errorf("failed to read targets file %q: %w", targetsFile, err)
				}
			} else {
				raw, err = io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return fmt.Errorf("failed to read targets from stdin: %w", err)
				}
			}
			var targets []domain.BatchReadTarget
			if err := json.Unmarshal(raw, &targets); err != nil {
				return fmt.Errorf("invalid targets JSON: %w", err)
			}
			result, err := tools.PerformBatchRead(state.root, targets)
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	batchReadCmd.Flags().StringVar(&targetsFile, "targets-file", "", "Path to JSON file containing ordered targets array (reads stdin when omitted or '-')")

	var mapPath string
	var mapGlob string
	var mapLang string
	var mapMaxBytes int
	var mapMaxDepth int
	mapCmd := &cobra.Command{
		Use:   "map",
		Short: "Build a token-budgeted polyglot repository map",
		Annotations: map[string]string{
			skipDBAnnotation: "true",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := tools.PerformMap(state.root, tools.MapOptions{
				Ctx:              cmd.Context(),
				IgnoredDirs:      state.cfg.IgnoredDirs,
				IndexSensitive:   state.cfg.IndexSensitive,
				CustomExtensions: state.cfg.Extensions,
				CustomExactNames: state.cfg.ExactNames,
				PathPrefix:       mapPath,
				Glob:             mapGlob,
				Lang:             mapLang,
				MaxBytes:         mapMaxBytes,
				MaxDepth:         mapMaxDepth,
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	mapCmd.Flags().StringVar(&mapPath, "path", "", "Restrict map to a root-relative directory or file prefix")
	mapCmd.Flags().StringVar(&mapGlob, "glob", "", "Restrict map by path or basename glob (supports **)")
	mapCmd.Flags().StringVar(&mapLang, "lang", "", "Restrict map to a canonical language or alias (e.g. go, ts, python)")
	mapCmd.Flags().IntVar(&mapMaxBytes, "max-bytes", config.DefaultMapMaxBytes, "Maximum JSON payload bytes (1 to 16384)")
	mapCmd.Flags().IntVar(&mapMaxDepth, "max-depth", 0, "Maximum directory depth (0 for unlimited)")

	rootCmd.AddCommand(indexCmd, searchCmd, filesCmd, outlineCmd, readCmd, batchReadCmd, mapCmd, editCmd, statusCmd, newMCPCommand(state))
	rootCmd.SilenceUsage = true
	rootCmd.SilenceErrors = true

	return rootCmd
}

func writeJSON(w io.Writer, v any) error {
	out, err := tools.EncodeJSON(v)
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}
	_, err = fmt.Fprintln(w, out)
	return err
}
