package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/closedloop"
)

func Test_approveFinding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		interactive, accepts bool
	}{
		{name: "端末がなければ表示も承認もしない"},
		{name: "応答が窓 ID と異なれば承認しない", interactive: true},
		{name: "表示し窓 ID を入力された所見だけ承認する", interactive: true, accepts: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newRepo(t)
			ev := closedloop.Event{Kind: closedloop.EventSessionStart, Agent: "codex", SessionID: "approve-test"}
			require.NoError(t, st.OnEvent(ev, false))
			id, err := st.Worker(ev.SessionID, "finding", "", workerNote)
			require.NoError(t, err)
			var out bytes.Buffer
			answer := "no\n"
			if tc.accepts || !tc.interactive {
				answer = id + "\n"
			}
			err = approveFinding(st, id, tc.interactive, strings.NewReader(answer), &out)
			if tc.accepts {
				require.NoError(t, err)
				assert.Contains(t, out.String(), "原因を表示する。")
			} else {
				require.ErrorIs(t, err, errFindingApproval)
			}
			if !tc.interactive {
				assert.Empty(t, out.String())
			}
			ws, err := st.Windows()
			require.NoError(t, err)
			require.Len(t, ws, 1)
			assert.Equal(t, tc.accepts, ws[0].FindingApproved)
		})
	}
}
