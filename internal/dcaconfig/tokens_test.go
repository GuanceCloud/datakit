// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dcaconfig

import (
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/require"
)

func TestDatawayConfigRoundTrip(t *testing.T) {
	for _, config := range []string{
		"[dataway]\r\nurls = [\r\n  'https://a?x=1&token=secret-one#frag',\r\n  \"https://b?token=secret-two\",\r\n]\r\n",
		`dataway = { url = "https://a?%74oken=secret-escaped&x=1", token = 'secret-legacy' }`,
		"dataway.'urls' = [\"\"\"https://a?to\\u006ben=secret-escaped\"\"\"]",
		"[aggregator]\nendpoints = ['https://a?token=secret-%26one&token=secret-two']",
		"\uFEFF[dataway]\r\nurls = ['https://a?token=secret-bom']",
		"[DATAWAY]\nTOKEN = 'secret-legacy'",
	} {
		view, err := Read(config)
		require.NoError(t, err)
		require.NotEmpty(t, view.Revision)
		require.Contains(t, view.Content, Mask)
		require.NotRegexp(t, `secret-(one|two|escaped|legacy|%26one|bom)`, view.Content)
		saved, err := Merge(view.Content+"\n# edited", config, view.Revision)
		require.NoError(t, err)
		require.Equal(t, config+"\n# edited", saved)
	}
}

func TestConfigKeyMatchesTOMLDecoder(t *testing.T) {
	const current = `dataway.urls = ['https://example.invalid?token=test-value']`
	view, err := Read(current)
	require.NoError(t, err)

	// Change the spelling of the key in an already masked edit.
	key := strconv.Quote(strings.Map(unicode.SimpleFold, "urls"))
	edited := strings.Replace(view.Content, "urls", key, 1) + "\n# edited"
	var cfg struct {
		Dataway struct {
			URLs []string `toml:"urls"`
		} `toml:"dataway"`
	}
	_, err = toml.Decode(edited, &cfg)
	require.NoError(t, err)
	require.Equal(t, []string{"https://example.invalid?token=" + Mask}, cfg.Dataway.URLs)
	require.True(t, Edit{Config: edited}.NeedsMerge())

	saved, err := Merge(edited, current, view.Revision)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(edited, Mask, "test-value", 1), saved)
	reopened, err := Read(saved)
	require.NoError(t, err)
	require.Equal(t, edited, reopened.Content)
}

func TestOnlyActiveDatawayTokenIsMasked(t *testing.T) {
	const config = `[dataway]
# token = "commented-value"
urls = [
  # "https://backup.invalid?token=commented-url",
  "https://active.invalid?tag=a#b&token=active-value",
] # https://old.invalid?token=inline-comment
`
	view, err := Read(config)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(config, "active-value", Mask, 1), view.Content)
	saved, err := Merge(view.Content, config, view.Revision)
	require.NoError(t, err)
	require.Equal(t, config, saved)
}

func TestDatawayConfigEdits(t *testing.T) {
	current := `dataway.urls = ['https://first?token=secret-one', 'https://second?token=secret-two']`
	view, err := Read(current)
	require.NoError(t, err)
	swapped := `dataway.urls = ['https://second?token=******', 'https://first?token=******']`
	got, err := Merge(swapped, current, view.Revision)
	require.NoError(t, err)
	require.Equal(t, `dataway.urls = ['https://second?token=secret-two', 'https://first?token=secret-one']`, got)
	_, err = Merge(swapped, current+"\n", view.Revision)
	require.ErrorIs(t, err, ErrConflict)
	_, err = Merge(strings.Replace(view.Content, "first", "other", 1), current, view.Revision)
	require.ErrorIs(t, err, ErrUnmatched)
	got, err = Merge(`dataway.urls = ['https://other?token=new-token']`, current, view.Revision)
	require.NoError(t, err)
	require.Equal(t, `dataway.urls = ['https://other?token=new-token']`, got)
	got, err = Merge("dataway.urls = []", current, view.Revision)
	require.NoError(t, err)
	require.Equal(t, "dataway.urls = []", got)

	dup := strings.Replace(current, "second", "first", 1)
	dupView, err := Read(dup)
	require.NoError(t, err)
	got, err = Merge(dupView.Content, dup, dupView.Revision)
	require.NoError(t, err)
	require.Equal(t, dup, got)
	partial := strings.Replace(dupView.Content, Mask, "replacement", 1)
	got, err = Merge(partial, dup, dupView.Revision)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(dup, "secret-one", "replacement", 1), got)
	_, err = Merge(`dataway.urls = ['https://first?token=******']`, dup, dupView.Revision)
	require.ErrorIs(t, err, ErrUnmatched)
	_, err = Read("[dataway]\nurls = [\"https://a?token=secret-unclosed")
	require.ErrorIs(t, err, ErrInvalid)
}

func TestReadUnrelatedInvalidCollectorDraft(t *testing.T) {
	const draft = "# https://docs.invalid/dataway guide\n[[inputs.win]]\npath = 'C:\\logs\\dataway'\ninterval = ["
	view, err := Read(draft)
	require.NoError(t, err)
	require.Equal(t, draft, view.Content)
}

func TestReadInvalidDatawayDraft(t *testing.T) {
	view, err := Read("dataway.urls = [")
	require.ErrorIs(t, err, ErrInvalid)
	require.Empty(t, view.Content)
}

func TestFoldedMaskedURL(t *testing.T) {
	const endpoint = "https://example.invalid?token=" + Mask
	const want = "dataway.url = \"" + endpoint + "\""

	// Folding an already-masked URL should give the same editable view at
	// every line width, including for clients that save without a revision.
	for cut := 1; cut < len(endpoint); cut++ {
		config := "dataway.url = \"\"\"" + endpoint[:cut] + "\\\n  " + endpoint[cut:] + "\"\"\""
		view, err := Read(config)
		require.NoError(t, err)
		require.Equalf(t, want, view.Content, "line break at byte %d", cut)
		require.True(t, Edit{Config: config}.NeedsMerge())
	}
}

func TestEscapedPlaceholder(t *testing.T) {
	current := `dataway.token = 'test-old-token'`
	edit := Edit{Config: `dataway.token = "\u002a\u002A\U0000002a\u002a\u002a\u002a"`}
	require.True(t, edit.NeedsMerge())
	got, err := Merge(edit.Config, current, "")
	require.NoError(t, err)
	require.Equal(t, current, got)
}

func TestTokenPreviewMerge(t *testing.T) {
	const token = "tkn_12c6abcd01234567890123456789f153"
	const preview = "tkn_12c6******f153"
	const config = `dataway.token = 'TOKEN'
dataway.urls = ['https://example.invalid?token=TOKEN']
aggregator.endpoints = ['https://example.invalid?token=TOKEN']`
	current := strings.ReplaceAll(config, "TOKEN", token)
	view, err := Read(current)
	require.NoError(t, err)
	require.Equal(t, strings.ReplaceAll(config, "TOKEN", preview), view.Content)
	for _, placeholder := range []string{preview, Mask} {
		edit := strings.ReplaceAll(config, "TOKEN", placeholder)
		require.True(t, Edit{Config: edit}.NeedsMerge())
		got, err := Merge(edit, current, view.Revision)
		require.NoError(t, err)
		require.Equal(t, current, got)
	}

	rotated := strings.Replace(view.Content, preview, "replacement", 1)
	got, err := Merge(rotated, current, view.Revision)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(current, token, "replacement", 1), got)
	_, err = Merge(strings.Replace(view.Content, "f153", "f154", 1), current, view.Revision)
	require.ErrorIs(t, err, ErrUnmatched)
}

func TestReorderTokenPreviewsOnSameEndpoint(t *testing.T) {
	const first = "tkn_12c6privatevaluef153"
	const second = "tkn_abcdprivatevalue2026"
	config := func(a, b string) string {
		return "dataway.urls = ['https://a?token=" + a + "', 'https://a?token=" + b + "']"
	}
	current := config(first, second)
	swapped := config("tkn_abcd******2026", "tkn_12c6******f153")
	got, err := Merge(swapped, current, "")
	require.NoError(t, err)
	require.Equal(t, config(second, first), got)
	_, err = Merge(strings.Replace(swapped, "https://a", "https://b", 1), current, "")
	require.ErrorIs(t, err, ErrUnmatched)
}
