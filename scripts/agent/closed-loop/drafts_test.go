package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_draftSources(t *testing.T) {
	t.Parallel()
	t.Run("壊れた Issue 一覧を拒否する", func(t *testing.T) {
		t.Parallel()
		run := func(_ []byte, _ string, args ...string) ([]byte, error) {
			if args[0] == "repo" {
				return []byte("PUBLIC"), nil
			}
			return []byte("{"), nil
		}
		_, _, err := draftSources(run, "owner/repo")
		require.ErrorIs(t, err, errDraft)
	})
	t.Run("非公開リポジトリは送出候補を読まない", func(t *testing.T) {
		t.Parallel()
		run := func(_ []byte, _ string, args ...string) ([]byte, error) {
			require.Equal(t, []string{"repo", "view"}, args[:2])
			return []byte("PRIVATE"), nil
		}
		_, _, err := draftSources(run, "owner/repo")
		require.ErrorIs(t, err, errDraft)
	})
}

func Test_integrationDrafts(t *testing.T) {
	t.Parallel()
	title, body := render(sampleSummary())
	_, note := workerFinding(workerNote, []string{"feedback/tooling"})
	sources := func(t *testing.T, used string) []byte {
		t.Helper()
		var feed bytes.Buffer
		for _, n := range []int{1, 2, 3} {
			require.NoError(t, json.NewEncoder(&feed).Encode(map[string]any{
				"number": n, "title": title, "body": body + note, "state": "open", "association": "MEMBER",
				"labels": []string{"feedback", "feedback/tooling"},
			}))
		}
		if used != "" {
			require.NoError(t, json.NewEncoder(&feed).Encode(map[string]any{
				"number": 91, "body": used, "author": "github-actions[bot]", "authorType": "Bot",
			}))
		}
		return feed.Bytes()
	}
	for _, tc := range []struct {
		name, proposal string
		wantErr        bool
		wantCalls      int
	}{
		{name: "公開済みの候補の組だけを1度作る", proposal: `{"groups":[[2,1],[1,3]]}`, wantCalls: 1},
		{name: "再投稿しない", proposal: `{"groups":[[2,1]]}`, wantCalls: 1},
		{name: "後ろの群に未知の番号があれば書き込まない", proposal: `{"groups":[[1,2],[1,4]]}`, wantErr: true},
		{name: "同じ Issue を群の中で重ねない", proposal: `{"groups":[[1,1]]}`, wantErr: true},
		{name: "モデルの自由記述を受け付けない", proposal: `{"groups":[[1,2]],"body":"任意の本文"}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls, used := 0, ""
			run := func(stdin []byte, tool string, args ...string) ([]byte, error) {
				switch {
				case tool == "git":
					return []byte("https://github.com/owner/repo"), nil
				case args[0] == "repo":
					return []byte("PUBLIC"), nil
				case args[0] == "api":
					return sources(t, used), nil
				case args[0] == "issue" && args[1] == "create":
					calls++
					used, _, _ = strings.Cut(string(stdin), "\n")
					assert.Equal(t, draftMarker+"1,2 -->", used)
					assert.Contains(t, string(stdin), "- #1\n- #2\n")
					return fmt.Appendf(nil, "https://github.com/owner/repo/issues/91\n"), nil
				default:
					t.Fatalf("想定外の呼び出し: %v", args)
					return nil, nil
				}
			}
			if tc.wantErr {
				require.ErrorIs(t, integrationDrafts("publish-drafts", tc.proposal, run, io.Discard), errDraft)
			} else {
				var out bytes.Buffer
				require.NoError(t, integrationDrafts("draft-prompt", "", run, &out))
				assert.Contains(t, out.String(), "原因を表示する。")
				require.NoError(t, integrationDrafts("publish-drafts", tc.proposal, run, io.Discard))
				require.NoError(t, integrationDrafts("publish-drafts", tc.proposal, run, io.Discard))
			}
			assert.Equal(t, tc.wantCalls, calls)
		})
	}
}
