package main

import (
	"bytes"
	"encoding/json"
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

func Test_readDraftIssues(t *testing.T) {
	t.Parallel()
	t.Run("公開リポジトリから候補一覧を取得する", func(t *testing.T) {
		t.Parallel()
		run := func(_ []byte, _ string, args ...string) ([]byte, error) {
			if args[0] == "repo" {
				return []byte("PUBLIC"), nil
			}
			assert.Contains(t, args, "repos/owner/repo/issues?state=all&per_page=100")
			return []byte("{\"number\":3}\n"), nil
		}
		data, err := readDraftIssues(run, "owner/repo")
		require.NoError(t, err)
		assert.Contains(t, string(data), "\"number\":3")
	})
}

func Test_trustedDraftAuthor(t *testing.T) {
	t.Parallel()
	t.Run("共同編集者を認め外部の投稿者を除く", func(t *testing.T) {
		t.Parallel()
		assert.True(t, trustedDraftAuthor(draftIssue{Association: "COLLABORATOR"}))
		assert.False(t, trustedDraftAuthor(draftIssue{Association: "CONTRIBUTOR"}))
	})
}

func Test_parseDraftSources(t *testing.T) {
	t.Parallel()
	t.Run("未承認の投稿者の番号を取り込まない", func(t *testing.T) {
		t.Parallel()
		_, used, err := parseDraftSources([]byte("{\"number\":1,\"body\":\"" + draftMarker + "7 -->\",\"association\":\"NONE\"}\n" +
			"{\"number\":2,\"body\":\"" + draftMarker + "8 -->\",\"association\":\"OWNER\"}"))
		require.NoError(t, err)
		assert.Equal(t, map[int]bool{8: true}, used)
	})
}

func Test_markDraftReferences(t *testing.T) {
	t.Parallel()
	t.Run("既定の bot と正の番号を認める", func(t *testing.T) {
		t.Parallel()
		used := map[int]bool{}
		item := draftIssue{Body: draftMarker + "1,0,other,2 -->\r\n後続の行", Author: "github-actions[bot]", AuthorType: "Bot"}
		markDraftReferences(item, false, used)
		assert.Equal(t, map[int]bool{1: true, 2: true}, used)
	})
}

func Test_candidateFinding(t *testing.T) {
	t.Parallel()
	t.Run("公開用の所見がある未解決 Issue を選ぶ", func(t *testing.T) {
		t.Parallel()
		title, body := render(sampleSummary())
		_, finding := workerFinding(workerNote, []string{"feedback/tooling"})
		item := draftIssue{Number: 1, Body: body + finding, State: "open", Title: title, Labels: []string{"feedback", "feedback/tooling"}}
		source, ok := candidateFinding(item)
		require.True(t, ok)
		assert.Equal(t, draftFeedback{Number: 1, Body: finding, Labels: []string{"feedback/tooling"}}, source)
		item.State = "closed"
		_, ok = candidateFinding(item)
		assert.False(t, ok)
	})
}

func Test_parseDraftGroups(t *testing.T) {
	t.Parallel()
	t.Run("群を受け付け続く JSON 値を拒否する", func(t *testing.T) {
		t.Parallel()
		sources := []draftFeedback{{Number: 1, Labels: []string{"feedback/tooling"}}, {Number: 2, Labels: []string{"feedback/tooling"}}}
		groups, err := parseDraftGroups(`{"groups":[[1,2]]}`, sources, nil)
		require.NoError(t, err)
		assert.Equal(t, [][]int{{1, 2}}, groups)
		_, err = parseDraftGroups(`{"groups":[[1,2]]} {}`, sources, nil)
		require.ErrorIs(t, err, errDraft)
	})
}

func Test_validDraftGroup(t *testing.T) {
	t.Parallel()
	t.Run("分類を共有する群と起票済みの群を選別する", func(t *testing.T) {
		t.Parallel()
		eligible := map[int][]string{1: {"feedback/tooling"}, 2: {"feedback/scope"}}
		assert.False(t, validDraftGroup([]int{1, 2}, eligible, nil))
		assert.True(t, validDraftGroup([]int{1, 3}, eligible, map[int]bool{3: true}))
		assert.False(t, validDraftGroup([]int{1, 3, 3}, eligible, map[int]bool{3: true}))
	})
}

func Test_createIntegrationDraft(t *testing.T) {
	t.Parallel()
	t.Run("候補番号を整列して送出し作成番号を読む", func(t *testing.T) {
		t.Parallel()
		run := func(stdin []byte, tool string, args ...string) ([]byte, error) {
			assert.Equal(t, "gh", tool)
			assert.Contains(t, args, "[feedback integration] #1 ほか")
			assert.True(t, strings.HasPrefix(string(stdin), draftMarker+"1,2 -->\n"))
			return []byte("https://github.com/owner/repo/issues/91\n"), nil
		}
		number, err := createIntegrationDraft(run, "owner/repo", []int{2, 1})
		require.NoError(t, err)
		assert.Equal(t, 91, number)
	})
	for _, tc := range []struct {
		name, response string
		commandErr     error
	}{
		{name: "外部コマンドの失敗", commandErr: errDraft},
		{name: "別リポジトリの作成 URL", response: "https://github.com/owner/other/issues/91"},
	} {
		t.Run(tc.name+"は作成番号を返さない", func(t *testing.T) {
			t.Parallel()
			run := func([]byte, string, ...string) ([]byte, error) { return []byte(tc.response), tc.commandErr }
			n, err := createIntegrationDraft(run, "owner/repo", []int{1, 2})
			require.ErrorIs(t, err, errDraft)
			assert.Zero(t, n)
		})
	}
}

func integrationDraftSourcesFixture(t *testing.T, used string) []byte {
	t.Helper()
	title, body := render(sampleSummary())
	_, note := workerFinding(workerNote, []string{"feedback/tooling"})
	var feed bytes.Buffer
	for _, n := range []int{1, 2, 3, 4} {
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

func integrationDraftRunner(t *testing.T, createErr bool, calls *int) runFunc {
	t.Helper()
	used := ""
	return func(stdin []byte, tool string, args ...string) ([]byte, error) {
		t.Helper()
		switch {
		case tool == "git":
			return []byte("https://github.com/owner/repo"), nil
		case args[0] == "repo":
			return []byte("PUBLIC"), nil
		case args[0] == "api":
			return integrationDraftSourcesFixture(t, used), nil
		case args[0] == "issue" && args[1] == "create":
			*calls++
			used, _, _ = strings.Cut(string(stdin), "\n")
			assert.Equal(t, draftMarker+"1,2 -->", used)
			assert.Contains(t, string(stdin), "- #1\n- #2\n")
			if createErr {
				return nil, errDraft
			}
			return []byte("https://github.com/owner/repo/issues/91\n"), nil
		default:
			t.Fatalf("想定外の呼び出し: %v", args)
			return nil, nil
		}
	}
}

func Test_integrationDrafts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, proposal string
		wantErr        bool
		wantCalls      int
		createErr      bool
	}{
		{name: "公開済みの候補の組だけを1度作る", proposal: `{"groups":[[2,1],[1,3]]}`, wantCalls: 1},
		{name: "再投稿しない", proposal: `{"groups":[[2,1]]}`, wantCalls: 1},
		{name: "後ろの群に未知の番号があれば書き込まない", proposal: `{"groups":[[1,2],[1,5]]}`, wantErr: true},
		{name: "最初の起票に失敗したら次の起票を行わない", proposal: `{"groups":[[1,2],[3,4]]}`, wantErr: true, wantCalls: 1, createErr: true},
		{name: "同じ Issue を群の中で重ねない", proposal: `{"groups":[[1,1]]}`, wantErr: true},
		{name: "モデルの自由記述を受け付けない", proposal: `{"groups":[[1,2]],"body":"任意の本文"}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			run := integrationDraftRunner(t, tc.createErr, &calls)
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
