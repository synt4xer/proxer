package tools_test

import (
	"path/filepath"
	"testing"

	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/indexer"
	"github.com/synt4xer/proxer/internal/tools"
)

func BenchmarkPolyglotColdIndex(b *testing.B) {
	root := b.TempDir()
	buildPolyglotFixture(b, root)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		dbPath := filepath.Join(b.TempDir(), config.DBFile)
		db, err := database.Open(dbPath, database.OpenOptions{Chunking: indexer.Chunking()})
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()

		if _, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs); err != nil {
			b.Fatal(err)
		}

		b.StopTimer()
		db.Close()
	}
}

func BenchmarkPolyglotNoOpRefresh(b *testing.B) {
	root := b.TempDir()
	buildPolyglotFixture(b, root)

	dbPath := filepath.Join(b.TempDir(), config.DBFile)
	db, err := database.Open(dbPath, database.OpenOptions{Chunking: indexer.Chunking()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })

	if _, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPolyglotSearchCommonTerm(b *testing.B) {
	root := b.TempDir()
	buildPolyglotFixture(b, root)

	dbPath := filepath.Join(b.TempDir(), config.DBFile)
	db, err := database.Open(dbPath, database.OpenOptions{Chunking: indexer.Chunking()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })

	if _, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := tools.PerformSearch(db, root, "return", tools.SearchOptions{Limit: 5, NoRefresh: true})
		if err != nil {
			b.Fatal(err)
		}
		if len(resp.Results) == 0 {
			b.Fatal("expected results")
		}
	}
}

func BenchmarkPolyglotSearchRareLiteral(b *testing.B) {
	root := b.TempDir()
	buildPolyglotFixture(b, root)

	dbPath := filepath.Join(b.TempDir(), config.DBFile)
	db, err := database.Open(dbPath, database.OpenOptions{Chunking: indexer.Chunking()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })

	if _, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := tools.PerformSearch(db, root, "ResolveFailoverUpstream", tools.SearchOptions{Limit: 5, NoRefresh: true})
		if err != nil {
			b.Fatal(err)
		}
		if len(resp.Results) == 0 {
			b.Fatal("expected results")
		}
	}
}

func BenchmarkPolyglotSearchAndRead(b *testing.B) {
	root := b.TempDir()
	buildPolyglotFixture(b, root)

	dbPath := filepath.Join(b.TempDir(), config.DBFile)
	db, err := database.Open(dbPath, database.OpenOptions{Chunking: indexer.Chunking()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })

	if _, err := indexer.IndexProject(db, root, config.DefaultIgnoredDirs); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := tools.PerformSearch(db, root, "VerifyAccessToken", tools.SearchOptions{Limit: 5, NoRefresh: true})
		if err != nil {
			b.Fatal(err)
		}
		if len(resp.Results) == 0 {
			b.Fatal("expected results")
		}
		top := resp.Results[0]
		if _, err := tools.PerformRead(root, top.Filepath, max(1, top.Line-10), top.Line+25); err != nil {
			b.Fatal(err)
		}
	}
}
