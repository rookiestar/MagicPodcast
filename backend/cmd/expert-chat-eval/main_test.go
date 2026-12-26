package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"magicpodcast/internal/models"
)

func TestFixedQuestions(t *testing.T) {
	qs, err := questions("../../../scripts/expert766/qa-holdout.tsv")
	require.NoError(t, err)
	require.Len(t, qs, 34)
	seen := map[uint]uint{}
	episodes := map[uint]bool{}
	for _, q := range qs {
		if prev := seen[q.Person]; prev != 0 {
			require.Equal(t, prev, q.Episode)
		}
		seen[q.Person] = q.Episode
		episodes[q.Episode] = true
	}
	require.Len(t, seen, 8)
	require.Len(t, episodes, 6)
}

func TestRejectUnexpectedOutputPath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "questions.tsv")
	require.NoError(t, os.WriteFile(p, []byte("id\tepisode\tperson\tfragment\tquestion\n../bad\t1\t2\t3\texample"), 0600))
	_, err := questions(p)
	require.Error(t, err)
}

func TestReadOnlyReplayDoesNotChangeSavedProfiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "fixture.sqlite")
	db, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(models.ExpertsCreateTableSQL).Error)
	require.NoError(t, db.Exec("INSERT INTO experts(id,display_name) VALUES(7,'original')").Error)
	conn, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	ro, err := gorm.Open(sqlite.Open("file:"+file+"?mode=ro"), &gorm.Config{})
	require.NoError(t, err)
	conn, err = ro.DB()
	require.NoError(t, err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	require.NoError(t, setup(t.Context(), ro, nil, nil))
	require.NoError(t, ro.Exec("INSERT INTO temp.experts(id,display_name) VALUES(7,'temporary')").Error)
	var title string
	require.NoError(t, ro.Raw("SELECT display_name FROM experts WHERE id=7").Scan(&title).Error)
	require.Equal(t, "temporary", title)
	require.NoError(t, ro.Raw("SELECT display_name FROM main.experts WHERE id=7").Scan(&title).Error)
	require.Equal(t, "original", title)
}
