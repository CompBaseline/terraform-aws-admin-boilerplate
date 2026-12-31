package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// 続けて作る列の操作。段1 から段5 は stageOp が名付けます。
const (
	opOwners    = "CODEOWNERS の所有者を替える"
	opStart     = "開始の木を作る"
	opNotes     = "複製元のリリースノートを消す"
	opValues    = "bootstrap の間の値と管理のリポジトリの値を入れる"
	opSlack     = "Slack の宛先を替える"
	opExecutor  = "一時の実行者を外す"
	opCenter    = "Identity Center を有効に戻す"
	opCreating  = "creating を外す"
	opMark      = "立ち上げの印を外す"
	opApprovers = "立ち上げの承認者を外す"
	opConfig    = "監査の段 config"
	opReader    = "監査の段 reader"
	opLedger    = "監査の段 ledger"
	opLedgerKey = "監査の段 ledger-key"
)

func stageOp(n int) string { return "段" + strconv.Itoa(n) }

// chainStep は、続けて作る列の変更1つと、その後の木の在るべき状態です。
type chainStep struct {
	env, op string
	// stage は、env の段の名前（allowedStages の値）。管理アカウントの操作と監査の段では空。
	stage  string
	audit  auditStep
	ledger string
}

func (s chainStep) String() string { return s.env + ": " + s.op }

// chainSteps は、管理アカウントは docs/setup/admin.md の3節、ほかは docs/setup/account.md 4節の2つの表の順です。道具（starting-tree）の順の宣言からは作りません。
func chainSteps() []chainStep {
	steps := []chainStep{
		{"admin", opOwners, "", auditComplete, ledgerKeyed},
		{"admin", opStart, "", auditNone, ledgerUnplaced},
		{"admin", opNotes, "", auditNone, ledgerUnplaced},
		{"admin", opValues, "", auditNone, ledgerUnplaced},
		{"admin", opSlack, "", auditNone, ledgerUnplaced},
		{"admin", opApprovers, "", auditNone, ledgerUnplaced},
		{"admin", opExecutor, "", auditNone, ledgerUnplaced},
		{"admin", opCenter, "", auditNone, ledgerUnplaced},
	}

	member := func(env string, before, placed, closed auditStep) {
		steps = append(steps,
			chainStep{env, stageOp(1), untouched, before, ledgerUnplaced},
			chainStep{env, stageOp(2), "段2 まで", before, ledgerUnplaced},
			chainStep{env, opCreating, "段2 まで", before, ledgerUnplaced},
			chainStep{env, stageOp(3), "段3 まで", placed, ledgerUnplaced},
			chainStep{env, opMark, "段3 まで（印を外した後）", placed, ledgerUnplaced},
			chainStep{env, opApprovers, "段3 まで（承認者も外した後）", placed, ledgerUnplaced},
			chainStep{env, stageOp(4), "一時の module を手放す途中", placed, ledgerUnplaced},
			chainStep{env, stageOp(5), doneStage, closed, ledgerUnplaced},
		)
	}

	member(logArchive, auditNone, auditVault, auditVault)
	steps = append(steps, chainStep{logArchive, opConfig, "", auditConfig, ledgerUnplaced})
	member("security", auditConfig, auditTrail, auditTrail)
	steps = append(steps, chainStep{logArchive, opReader, "", auditReader, ledgerUnplaced})
	member("dev", auditReader, auditReader, auditReader)
	member("stg", auditReader, auditReader, auditReader)
	member("prd", auditReader, auditReader, auditClosed)

	return append(steps,
		chainStep{logArchive, opLedger, "", auditClosed, ledgerPlaced},
		chainStep{"admin", opLedgerKey, "", auditComplete, ledgerKeyed},
	)
}

// wantState は、steps の at 番目の後の、木の在るべき状態を1行で述べます。
func wantState(steps []chainStep, at int) string {
	last := steps[at]
	if last.audit == auditComplete {
		return stateLine(nil, nil, last.audit, last.ledger)
	}

	stages := map[string]string{}
	for _, s := range steps[:at+1] {
		if s.stage != "" {
			stages[s.env] = s.stage
		}
	}

	var begun []string

	lines := make([]string, 0, len(members))

	for _, env := range members {
		if stages[env] != "" {
			begun = append(begun, env)
		} else {
			stages[env] = untouched
		}

		lines = append(lines, env+": "+stages[env])
	}

	return stateLine(lines, begun, last.audit, last.ledger)
}

// stateOf は、木の状態を wantState と同じ形で述べます。
func stateOf(t tree, kind stageKind) (string, []string) {
	stages, bad := stagesOf(t, kind)

	audit, more := auditFindings(t, stages)
	if bad = append(bad, more...); len(bad) != 0 {
		return "", bad
	}

	if kind == stageComplete {
		return stateLine(nil, nil, audit.step, audit.ledger), nil
	}

	return stateLine(stages, audit.begun, audit.step, audit.ledger), nil
}

func stateLine(stages, begun []string, audit auditStep, ledger string) string {
	return fmt.Sprintf("%s / 始めた env: %s / 監査の配線: %s / 台帳: %s", orNone(stages), orNone(begun), audit, ledger)
}

// change は、git diff-tree --raw の1行です。
type change struct{ before, after, status, path string }

var rawLine = regexp.MustCompile(`^:([0-7]{6}) ([0-7]{6}) [0-9a-f]+ [0-9a-f]+ ([AMDT])\t(.+)$`)

func parseRaw(out string) ([]change, []string) {
	var (
		changes []change
		bad     []string
	)

	for line := range strings.Lines(out) {
		m := rawLine.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if m == nil {
			bad = append(bad, fmt.Sprintf("git の差分の行を読めません: %q", line))

			continue
		}

		changes = append(changes, change{m[1], m[2], m[3], m[4]})
	}

	return changes, bad
}

const plainFile = "100644"

// changeFindings は、変更のうち、step に許したファイルと mode の外のものを返します。exact に在るパスは、どれも変わっていなければなりません。
func changeFindings(s chainStep, changes []change) []string {
	exact, loose := allowedChanges(s)

	var bad []string

	seen := make([]string, 0, len(changes))

	for _, c := range changes {
		key := c.status + " " + c.path
		seen = append(seen, key)

		switch {
		case !slices.Contains(exact, key) && !slices.ContainsFunc(loose, func(re *regexp.Regexp) bool { return re.MatchString(key) }):
			bad = append(bad, "変えてよいものの外です: "+key)
		case c.status == "A" && c.after != plainFile, c.status == "M" && c.before != c.after:
			bad = append(bad, fmt.Sprintf("mode が %s から %s です: %s", c.before, c.after, c.path))
		}
	}

	for _, want := range exact {
		if !slices.Contains(seen, want) {
			bad = append(bad, "変わっていません: "+want)
		}
	}

	return bad
}
