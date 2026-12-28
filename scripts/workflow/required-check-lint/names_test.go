package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_workflowNameFindings(t *testing.T) {
	t.Parallel()

	const jobs = "on:\n  workflow_call:\njobs:\n  a:\n    runs-on: x\n"
	called := func(expr string) wfDoc {
		return parsed(t, "wf/called.yaml", jobs+"    env:\n      E: ${{ "+expr+" }}\n")
	}
	caller := parsed(t, "wf/caller.yaml", "name: Caller Gate\n"+jobs)

	t.Run("比べる名前を持つ workflow が在れば違反0件", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, workflowNameFindings([]wfDoc{called("github.workflow == 'Caller Gate'"), caller}))
	})

	for name, expr := range map[string]string{
		"等しいかの比較":    "github.workflow == 'Renamed Gate'",
		"違うかの比較":     "github.workflow!='Renamed Gate'",
		"名前を左に置く比較":  "'Renamed Gate' == github.workflow",
		"同じ行の2つ目の比較": "github.workflow == 'Caller Gate' || github.workflow == 'Renamed Gate'",
	} {
		t.Run(name+"が、どの workflow の name でもない名前を持てば、その行を違反にする", func(t *testing.T) {
			t.Parallel()
			got := workflowNameFindings([]wfDoc{called(expr), caller})
			require.Len(t, got, 1)
			assert.Equal(t, "wf/called.yaml", got[0].File)
			assert.Equal(t, 7, got[0].Line)
			assert.Equal(t, "式が比べる名前 `Renamed Gate` を name に持つ workflow がありません", got[0].Message)
		})
	}

	t.Run("折り返した値の比較も、値の始まる行の違反にする", func(t *testing.T) {
		t.Parallel()
		got := workflowNameFindings([]wfDoc{parsed(t, "wf/a.yaml", jobs+"    if: >-\n      github.workflow\n      == 'Renamed Gate'\n")})
		require.Len(t, got, 1)
		assert.Equal(t, 6, got[0].Line)
	})

	t.Run("コメントの比較と、workflow_ref の比較は見ない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, workflowNameFindings([]wfDoc{
			parsed(t, "wf/a.yaml", "# github.workflow == 'Renamed Gate'\nname: A # github.workflow == 'Renamed Gate'\n"+jobs),
			called("github.workflow_ref == 'Renamed Gate' || 'Renamed Gate' == github.workflow_ref"),
		}))
	})
}

func Test_scalarNodes(t *testing.T) {
	t.Parallel()

	var got []string
	for _, n := range scalarNodes(yamlNode(t, "a: [b, {c: d}]\ne: f\n")) {
		got = append(got, n.Value)
	}
	assert.Equal(t, []string{"a", "b", "c", "d", "e", "f"}, got)
}
