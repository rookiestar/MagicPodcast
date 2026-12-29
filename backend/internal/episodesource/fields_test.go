package episodesource

import (
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
	"testing"
	"time"
)

func TestSourceFieldClassification(t *testing.T) {
	for _, pair := range [][2]string{{"a b", " a\n b "}, {"<p>鱼&amp;水</p>", "鱼&水"}, {"<a href='x'>字</a>", "<em>字</em>"}, {"e\u0301", "é"}, {"a<br>b", "a b"}, {"你<span>好</span>", "你好"}, {"标题<script>x</script>", "标题"}} {
		require.Equal(t, readableText(pair[0]), readableText(pair[1]))
	}
	before := models.Episode{Title: "A", ShowNotes: "1", Content: "abc"}
	after := before
	after.Title = "B"
	after.ShowNotes = "2"
	after.Content = "ab"
	after.EpisodeNo = "8"
	after.MediumURL = "audio"
	after.Duration = 3
	after.Link = "link"
	after.ImageURL = "image"
	after.EnclosureType = "audio"
	after.EnclosureLength = 5
	after.PublishedDate = time.Now()
	after.UpdatedDate = &after.PublishedDate
	after.GUID = "other"
	fields, triggers := Diff(&before, &after)
	require.Len(t, fields, 13)
	require.Equal(t, []string{"title", "show_notes", "content"}, triggers)
	for _, f := range fields {
		require.Contains(t, Values(&after), f)
	}
}
