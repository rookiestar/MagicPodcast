// Command expert-chat-eval compares first-stage retrieval on a read-only
// replay database. No account or model is needed unless -subscription is set.
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/experts"
	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

type question struct {
	ID              string
	Episode, Person uint
	Fragment        int
	Question        string
}
type result struct {
	question
	Old, Wiki               []int
	OldMS, WikiMS, AnswerMS int64
	OldCoverage             contentsearch.Coverage
	Answer                  string
	Sources                 []experts.ChatSource
	Failure                 string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func questions(path string) ([]question, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.Comma = '\t'
	r.FieldsPerRecord = 5
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	var out []question
	for i, row := range rows {
		if i == 0 {
			continue
		}
		ep, e1 := strconv.ParseUint(row[1], 10, 32)
		p, e2 := strconv.ParseUint(row[2], 10, 32)
		order, e3 := strconv.Atoi(row[3])
		if e1 != nil || e2 != nil || e3 != nil || ep == 0 || p == 0 || order < 0 || row[0] != fmt.Sprintf("h%02d", i) || strings.TrimSpace(row[4]) == "" {
			return nil, fmt.Errorf("invalid question %d", i)
		}
		out = append(out, question{row[0], uint(ep), uint(p), order, row[4]})
	}
	if len(out) == 0 {
		return nil, errors.New("empty question set")
	}
	return out, nil
}

// Use TEMP tables on the single read-only connection. No imported profiles,
// private workspaces, public pages or generated summaries enter this comparison.
func setup(ctx context.Context, db *gorm.DB, people *personidentity.Service, qs []question) error {
	for _, ddl := range []string{models.ExpertsCreateTableSQL, models.ExpertAppearancesCreateTableSQL, models.ExpertStatementsCreateTableSQL, models.ExpertPublicSourceCreateTableSQL, models.ExpertPublicCheckCreateTableSQL} {
		if err := db.Exec(strings.Replace(ddl, "CREATE TABLE", "CREATE TEMP TABLE", 1)).Error; err != nil {
			return err
		}
	}
	seen := map[uint]bool{}
	for _, q := range qs {
		if seen[q.Person] {
			continue
		}
		seen[q.Person] = true
		var link string
		if err := db.Raw("select link from episodes where id=? and deleted_at is null", q.Episode).Scan(&link).Error; err != nil {
			return err
		}
		if !strings.HasPrefix(link, "https://www.xiaoyuzhoufm.com/episode/") {
			return fmt.Errorf("episode %d lacks a public link", q.Episode)
		}
		view, err := people.ListEpisodePeople(ctx, q.Episode)
		if err != nil {
			return err
		}
		name := ""
		for _, p := range view.People {
			if p.ID == q.Person && p.Status == personidentity.StatusConfirmed {
				name = p.DisplayName
			}
		}
		if name == "" || view.SourceVersion == "" {
			return fmt.Errorf("missing confirmed appearance for %s", q.ID)
		}
		if err = db.Exec("insert into temp.experts(id,display_name) values(?,?)", q.Person, name).Error; err != nil {
			return err
		}
		if err = db.Exec("insert into temp.expert_appearances(expert_id,episode_id,person_id,source_version) values(?,?,?,?)", q.Person, q.Episode, q.Person, view.SourceVersion).Error; err != nil {
			return err
		}
	}
	return nil
}

func run() error {
	source := flag.String("db", "", "isolated replay database (read-only)")
	path := flag.String("questions", "../scripts/expert766/qa-holdout.tsv", "fixed TSV")
	dest := flag.String("out", "", "new result directory")
	first := flag.Int("first", 1, "first question number after a known terminal failure")
	live := flag.Bool("subscription", false, "run one real subscription answer at a time")
	flag.Parse()
	if *source == "" || *dest == "" {
		return errors.New("require -db and -out")
	}
	qs, err := questions(*path)
	if err != nil {
		return err
	}
	absolute, err := filepath.Abs(*source)
	if err != nil {
		return err
	}
	dsn := url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=ro"}
	db, err := gorm.Open(sqlite.Open(dsn.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	ctx := context.Background()
	// Disable the live vector socket: the replay must not query another index.
	if err := os.Setenv("MAGICPODCAST_PERSONA_VECTOR_SOCKET", ""); err != nil {
		return err
	}
	search, err := contentsearch.NewService(db)
	if err != nil {
		return err
	}
	people, err := personidentity.NewService(db, nil)
	if err != nil {
		return err
	}
	svc, err := experts.NewService(db, people)
	if err != nil {
		return err
	}
	if err := setup(ctx, db, people, qs); err != nil {
		return err
	}
	root, err := filepath.Abs(*dest)
	if err != nil {
		return err
	}
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	if *live {
		home := os.Getenv("CODEX_HOME")
		if home == "" {
			user, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			home = filepath.Join(user, ".codex")
		}
		auth, err := os.ReadFile(filepath.Join(home, "auth.json"))
		if err != nil {
			return err
		}
		var mode struct {
			Mode string `json:"auth_mode"`
		}
		if json.Unmarshal(auth, &mode) != nil || mode.Mode != "chatgpt" {
			return errors.New("subscription login required")
		}
		script, err := filepath.Abs("internal/codexruntime/runtime_host.py")
		if err != nil {
			return err
		}
		host, err := codexruntime.NewProcessHost(codexruntime.ProcessHostConfig{Command: []string{os.Getenv("MAGICPODCAST_PROCESSING_RUNTIME_PYTHON"), script}, WorkRoot: root, HTTPSProxy: os.Getenv("MAGICPODCAST_PROCESSING_RUNTIME_HTTPS_PROXY"), Profiles: codexruntime.DefaultProfiles()})
		if err != nil {
			return err
		}
		defer host.Close(ctx)
		svc.WithChatGenerator(&experts.SubscriptionChat{Runtime: host, WorkRoot: root})
	}
	if *first < 1 || *first > len(qs) {
		return errors.New("invalid starting question")
	}
	for _, q := range qs[*first-1:] {
		r := result{question: q}
		start := time.Now()
		old, err := search.Search(ctx, contentsearch.Request{Mode: contentsearch.Lexical, Query: q.Question, AnchorEpisodeID: q.Episode, Scope: contentsearch.Scope{EpisodeIDs: []uint{q.Episode}}, Filter: contentsearch.Filter{PersonID: &q.Person, SourceKind: contentsearch.SourceTranscript}, Limit: 10})
		if err != nil {
			return fmt.Errorf("%s old: %w", q.ID, err)
		}
		r.OldMS = time.Since(start).Milliseconds()
		r.OldCoverage = old.Coverage
		for _, h := range old.Hits {
			if h.EpisodeID != q.Episode || h.PersonID == nil || *h.PersonID != q.Person {
				return fmt.Errorf("old wrong attribution %s", q.ID)
			}
			r.Old = append(r.Old, h.FragmentOrder)
		}
		start = time.Now()
		sources, err := svc.PersonaSources(ctx, q.Person, q.Question, q.Episode)
		if err != nil {
			return err
		}
		r.WikiMS = time.Since(start).Milliseconds()
		for _, h := range sources {
			if h.EpisodeID != q.Episode || h.PersonID != q.Person {
				return fmt.Errorf("wrong attribution %s", q.ID)
			}
			r.Wiki = append(r.Wiki, h.FragmentOrder)
		}
		if len(sources) == 0 {
			return fmt.Errorf("no sources %s", q.ID)
		}
		if *live {
			start = time.Now()
			r.Answer, r.Sources, err = svc.AnswerPersona(ctx, q.Person, q.Question, q.Episode)
			r.AnswerMS = time.Since(start).Milliseconds()
			switch {
			case err != nil:
				r.Failure = err.Error()
			case strings.Contains(r.Answer, "本次回答超时"):
				r.Failure = "timeout"
			case !svc.ChatSourcesCurrent(ctx, q.Person, r.Sources):
				r.Failure = "expired"
			}
		}
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(root, q.ID+".json"), data, 0600); err != nil {
			return err
		}
		fmt.Printf("%s old=%v wiki=%v answer=%dms citations=%d\n", q.ID, r.Old, r.Wiki, r.AnswerMS, len(r.Sources))
		if r.Failure != "" {
			return errors.New(r.Failure)
		}
	}
	return nil
}
