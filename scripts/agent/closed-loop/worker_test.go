package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/closedloop"
)

const workerNote = "kind: tooling\n## Friction\n作業が止まった。\n## Evidence\nテストが失敗した。\n## Suggested Improvement\n原因を表示する。"

func Test_findingCategories(t *testing.T) {
	t.Parallel()
	t.Run("設定で許可した分類を返す", func(t *testing.T) {
		t.Parallel()
		cfg := closedloop.Config{Rules: []closedloop.Rule{{Label: "feedback/tooling"}, {Label: "feedback/scope"}}}
		assert.Equal(t, []string{"feedback/tooling", "feedback/scope"}, findingCategories(cfg))
	})
}

func Test_approvedFinding(t *testing.T) {
	t.Parallel()
	t.Run("承認した所見だけを返す", func(t *testing.T) {
		t.Parallel()
		w := closedloop.Window{Checkpoint: workerNote}
		labels := []string{"feedback/tooling"}
		label, body := approvedFinding(w, labels)
		assert.Empty(t, label)
		assert.Empty(t, body)
		w.FindingApproved = true
		label, body = approvedFinding(w, labels)
		assert.Equal(t, labels[0], label)
		assert.Contains(t, body, "原因を表示する。")
	})
}

func Test_workerFinding(t *testing.T) {
	t.Parallel()
	labels := []string{"feedback/tooling"}
	t.Run("分類と三項目で所見を組む", func(t *testing.T) {
		t.Parallel()
		label, body := workerFinding(workerNote, labels)
		assert.Equal(t, labels[0], label)
		assert.Contains(t, body, "原因を表示する。")
	})
	for _, tc := range []struct{ name, note string }{
		{"空", ""}, {"パス", workerNote + "/tmp/translated"}, {"長い数字", workerNote + " 123456789012"},
		{"メンション", workerNote + " @someone"}, {"想定外の見出し", workerNote + "\n## More"},
	} {
		t.Run(tc.name+"を受け付けない", func(t *testing.T) {
			t.Parallel()
			_, body := workerFinding(tc.note, labels)
			assert.Empty(t, body)
		})
	}
	t.Run("未設定の分類を受け付けない", func(t *testing.T) {
		t.Parallel()
		_, body := workerFinding(workerNote, nil)
		assert.Empty(t, body)
	})
}

func Test_workerSink(t *testing.T) {
	t.Parallel()
	issue := fmt.Sprintf("{\"number\":91,\"body\":%q}", workerSinkMarker)
	for _, tc := range []struct {
		name, data string
		number     int
		wantErr    bool
	}{
		{name: "専用 Issue がない"},
		{name: "専用 Issue を特定する", data: issue, number: 91},
		{name: "候補が複数あれば拒否する", data: issue + "\n" + issue, wantErr: true},
		{name: "壊れた一覧を拒否する", data: "{", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run := func(_ []byte, _ string, args ...string) ([]byte, error) {
				assert.Contains(t, strings.Join(args, " "), "repos/owner/repo/issues?")
				return []byte(tc.data), nil
			}
			n, err := workerSink(run, "owner/repo")
			if tc.wantErr {
				require.ErrorIs(t, err, errUnknown)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.number, n)
		})
	}
}

func Test_workerObservations(t *testing.T) {
	t.Parallel()
	t.Run("壊れたコメント一覧はエラーにする", func(t *testing.T) {
		t.Parallel()
		run := func([]byte, string, ...string) ([]byte, error) { return []byte("{"), nil }
		_, err := workerObservations(run, "owner/repo", 91)
		require.ErrorIs(t, err, errUnknown)
	})
	t.Run("未承認の投稿者と同じ窓の重複を除く", func(t *testing.T) {
		t.Parallel()
		s := sampleSummary()
		_, body := render(s)
		comment, err := json.Marshal(map[string]string{"body": workerCommentMarker + body, "association": "MEMBER"})
		require.NoError(t, err)
		run := func(_ []byte, _ string, args ...string) ([]byte, error) {
			assert.Contains(t, strings.Join(args, " "), "/issues/91/comments")
			return fmt.Appendf(nil, "%s\n%s\n%s", strings.ReplaceAll(string(comment), "MEMBER", "NONE"), comment, comment), nil
		}
		observations, err := workerObservations(run, "owner/repo", 91)
		require.NoError(t, err)
		require.Len(t, observations, 1)
		assert.Equal(t, s.closed, observations[s.id].closed)
		assert.True(t, observations[s.id].counts.known)
		assert.Equal(t, s.counts.toolCalls, observations[s.id].counts.toolCalls)
		assert.Equal(t, s.counts.toolFailures, observations[s.id].counts.toolFailures)
	})
}

func Test_sender_workerMetrics(t *testing.T) {
	t.Parallel()
	t.Run("応答を失っても既存の計測を再送しない", func(t *testing.T) {
		t.Parallel()
		st := newRepo(t)
		cfg := loadConfig(t, st)
		closedWindow(t, st, "worker-test", workTranscript(t))
		ws, err := st.Windows()
		require.NoError(t, err)
		w := ws[0]
		w.Worker = true
		var delivered []byte
		calls := 0
		run := func(stdin []byte, _ string, args ...string) ([]byte, error) {
			switch joined := strings.Join(args, " "); {
			case strings.Contains(joined, "labels="+workerSinkLabel):
				return fmt.Appendf(nil, "{\"number\":91,\"body\":%q}", workerSinkMarker), nil
			case strings.Contains(joined, "/issues/91/comments"):
				if delivered == nil {
					return nil, nil
				}
				return json.Marshal(map[string]string{"body": string(delivered), "association": "MEMBER"})
			default:
				calls++
				delivered = stdin
				return nil, errors.New("書き込んだ後で応答を失った")
			}
		}
		sd := sender{st: st, cfg: cfg, run: run, repo: "owner/repo", idx: map[string]indexEntry{}, log: io.Discard}
		require.ErrorIs(t, sd.workerMetrics(w, 0), errSend)
		assert.Equal(t, indexEntry{State: stateSending, WorkerSink: 91}, sd.idx[w.ID])
		require.NoError(t, sd.workerMetrics(w, 91))
		assert.Equal(t, 1, calls)
		assert.Equal(t, stateSent, sd.idx[w.ID].State)
		assert.Contains(t, string(delivered), workerCommentMarker)
		assert.NotContains(t, string(delivered), closedloop.ConfigFile)
	})
}
