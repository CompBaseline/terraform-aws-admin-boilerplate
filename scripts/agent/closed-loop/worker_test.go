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
	for _, data := range []string{"", issue, issue + "\n" + issue, "{"} {
		run := func(_ []byte, _ string, args ...string) ([]byte, error) {
			assert.Contains(t, strings.Join(args, " "), "repos/owner/repo/issues?")
			return []byte(data), nil
		}
		n, err := workerSink(run, "owner/repo")
		switch data {
		case "":
			require.NoError(t, err)
			assert.Zero(t, n)
		case issue:
			require.NoError(t, err)
			assert.Equal(t, 91, n)
		default:
			require.ErrorIs(t, err, errUnknown)
		}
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
}

func Test_sender_workerMetrics(t *testing.T) {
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
}
