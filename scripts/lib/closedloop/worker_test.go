package closedloop

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStore_Worker(t *testing.T) {
	t.Parallel()
	t.Run("通常窓に所見を保存し窓違いと閉鎖後の保存を拒否する", func(t *testing.T) {
		t.Parallel()
		st := NewStore(t.TempDir(), t.TempDir())
		event := Event{Kind: EventSessionStart, Agent: "codex", SessionID: "finding-session"}
		require.NoError(t, st.OnEvent(event, false))
		id, err := st.Worker(event.SessionID, "finding", "", "公開用の所見")
		require.NoError(t, err)
		_, err = st.Worker(event.SessionID, "finding", id+"-other", "上書き")
		require.ErrorIs(t, err, ErrNoWindow)
		w, err := st.readWindow(id)
		require.NoError(t, err)
		assert.False(t, w.Worker)
		assert.Equal(t, "公開用の所見", w.Checkpoint)
		event.Kind = EventSessionEnd
		require.NoError(t, st.OnEvent(event, false))
		_, err = st.Worker(event.SessionID, "finding", id, "閉鎖後の上書き")
		require.ErrorIs(t, err, ErrNoWindow)
	})
	t.Run("自動圧縮と再開を挟んでも担当窓を復元できる", func(t *testing.T) {
		t.Parallel()
		st := NewStore(t.TempDir(), t.TempDir())
		event := Event{Kind: EventSessionStart, Agent: "claude", SessionID: "worker-session"}
		require.NoError(t, st.OnEvent(event, false))

		id, err := st.Worker(event.SessionID, "start", "", "")
		require.NoError(t, err)
		idAgain, err := st.Worker(event.SessionID, "start", "", "")
		require.NoError(t, err)
		assert.Equal(t, id, idAgain)

		_, err = st.Worker(event.SessionID, "checkpoint", id+"-wrong", "別の窓")
		require.ErrorIs(t, err, ErrNoWindow)
		_, err = st.Worker(event.SessionID, "checkpoint", id, "公開用の所見")
		require.NoError(t, err)
		require.NoError(t, st.OnEvent(Event{Kind: EventPreCompact, Agent: event.Agent, SessionID: event.SessionID, Trigger: "auto"}, false))
		event.Source = "resume"
		require.NoError(t, st.OnEvent(event, false))
		resumed, err := st.Worker(event.SessionID, "status", "", "")
		require.NoError(t, err)
		assert.Equal(t, id, resumed)

		_, err = st.Worker(event.SessionID, "finish", id, "")
		require.NoError(t, err)
		_, err = st.Worker(event.SessionID, "finish", id, "")
		require.NoError(t, err)
		closed, err := st.readWindow(id)
		require.NoError(t, err)
		assert.Positive(t, closed.Closed)
		assert.Equal(t, "公開用の所見", closed.Checkpoint)
		next, err := st.Worker(event.SessionID, "start", "", "")
		require.NoError(t, err)
		assert.NotEqual(t, id, next)
	})
}

func TestStore_startWorker(t *testing.T) {
	t.Parallel()
	t.Run("開いている担当窓をもう一度開始しても同じ窓を返す", func(t *testing.T) {
		t.Parallel()
		st := NewStore(t.TempDir(), t.TempDir())
		ev := Event{Kind: EventSessionStart, Agent: "codex", SessionID: "worker-start"}
		require.NoError(t, st.OnEvent(ev, false))
		id, err := st.Worker(ev.SessionID, "start", "", "")
		require.NoError(t, err)
		w, err := st.readWindow(id)
		require.NoError(t, err)
		again, err := st.startWorker(w, ev.SessionID, time.Now())
		require.NoError(t, err)
		assert.Equal(t, id, again)
	})
}

func TestStore_updateWorker(t *testing.T) {
	t.Parallel()
	t.Run("所見の更新で公開承認を取り消す", func(t *testing.T) {
		t.Parallel()
		st := NewStore(t.TempDir(), t.TempDir())
		ev := Event{Kind: EventSessionStart, Agent: "codex", SessionID: "worker-checkpoint"}
		require.NoError(t, st.OnEvent(ev, false))
		id, err := st.Worker(ev.SessionID, "start", "", "")
		require.NoError(t, err)
		_, err = st.Worker(ev.SessionID, "checkpoint", id, "第1稿")
		require.NoError(t, err)
		require.NoError(t, st.ApproveFinding(id, "第1稿"))
		w, err := st.readWindow(id)
		require.NoError(t, err)
		_, err = st.updateWorker(w, "checkpoint", "第2稿", time.Now())
		require.NoError(t, err)
		w, err = st.readWindow(id)
		require.NoError(t, err)
		assert.Equal(t, "第2稿", w.Checkpoint)
		assert.False(t, w.FindingApproved)
	})
}

func TestStore_Finding(t *testing.T) {
	t.Parallel()
	t.Run("保存した所見は開いている間にだけ確認できる", func(t *testing.T) {
		t.Parallel()
		st := NewStore(t.TempDir(), t.TempDir())
		event := Event{Kind: EventSessionStart, Agent: "codex", SessionID: "finding-session"}
		require.NoError(t, st.OnEvent(event, false))
		id, err := st.Worker(event.SessionID, "finding", "", "公開用の所見")
		require.NoError(t, err)
		note, err := st.Finding(id)
		require.NoError(t, err)
		assert.Equal(t, "公開用の所見", note)
		event.Kind = EventSessionEnd
		require.NoError(t, st.OnEvent(event, false))
		_, err = st.Finding(id)
		require.ErrorIs(t, err, ErrNoWindow)
	})
}

func TestStore_ApproveFinding(t *testing.T) {
	t.Parallel()
	t.Run("確認後の書き換えは承認せず次の保存で承認を取り消す", func(t *testing.T) {
		t.Parallel()
		st := NewStore(t.TempDir(), t.TempDir())
		event := Event{Kind: EventSessionStart, Agent: "codex", SessionID: "approval-session"}
		require.NoError(t, st.OnEvent(event, false))
		id, err := st.Worker(event.SessionID, "finding", "", "第1稿")
		require.NoError(t, err)
		_, err = st.Worker(event.SessionID, "finding", id, "第2稿")
		require.NoError(t, err)
		require.ErrorIs(t, st.ApproveFinding(id, "第1稿"), ErrNoWindow)
		require.NoError(t, st.ApproveFinding(id, "第2稿"))
		w, err := st.readWindow(id)
		require.NoError(t, err)
		assert.True(t, w.FindingApproved)
		_, err = st.Worker(event.SessionID, "finding", id, "第3稿")
		require.NoError(t, err)
		w, err = st.readWindow(id)
		require.NoError(t, err)
		assert.False(t, w.FindingApproved)
	})
}
