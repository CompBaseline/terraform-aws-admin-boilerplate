// actions-cutoff-lint は、打ち切られた job でも Pull Request に結果が残ることを検査します。
//
// 3点を1本の走査にまとめています。どれか1つだけを直しても、Pull Request の読み手が何も得ないためです。
//
//  1. 全 job に timeout-minutes があること
//     無いと GitHub 既定の360分まで走り、1つのハングが runner を6時間押さえます。
//
//  2. コメント投稿ステップの if: が打ち切りに到達すること
//     **Actions は status 関数を含まない if: に暗黙の success() を前置します。** そのため打ち切られた
//     job はコメントステップを skip する一方、Fail ステップは赤くします。理由の読めない赤は、
//     どちらの半分より悪い状態です。ほかの job を待つ job がコメントするなら、その job の if: も同じです。
//
//  3. コメント投稿ステップの title: が打ち切り時の見出しを持つこと
//     tee で書きかけのファイルが残ると、コメント投稿は本文の有無では打ち切りを判別できません。
//
// 加えて、検査を1つの job の step に束ねた workflow の判定の step が、束ねた step の結果を漏れなく読むことを確かめます
// （[judgeFindings]）。読み落とした step は、落ちても判定が緑を返します。
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/lintreport"
	"scripts/lib/workflow"
	"scripts/lib/xerrors"
	"scripts/lib/yamlnode"
)

const (
	commentAction       = "./.github/actions/upsert-pr-comment"
	defaultWorkflowsDir = ".github/workflows"
)

var (
	jobLevelUses    = regexp.MustCompile(`^ {4}uses:\s*\S`)
	jobLevelTimeout = regexp.MustCompile(`^ {4}timeout-minutes:\s*\S`)
	commentUse      = workflow.UsesActionPattern(commentAction, true)
	cutOffHeading   = regexp.MustCompile(`CUT OFF`)
)

// 検査対象を1件も持たないまま成功で終えないための番兵。
var errNothingChecked = xerrors.New("検査対象の job が1件も見つかりません")

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if xerrors.Is(err, errNothingChecked) {
			log.Printf("❌ actions-cutoff-lint: %v", err)
			os.Exit(2)
		}
		log.Fatalf("❌ actions-cutoff-lint: %v", err)
	}
}

func run(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("actions-cutoff-lint", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("workflows", defaultWorkflowsDir, "workflow を探すディレクトリ")
	if err := fs.Parse(args); err != nil {
		return xerrors.Wrap(err, "引数の解釈")
	}

	entries, err := os.ReadDir(*dir)
	if err != nil {
		return xerrors.Wrapf(err, "%s の読み取り", *dir)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}

	var findings []lintreport.Finding
	jobs, steps, judges := 0, 0, 0

	for _, path := range workflow.SelectFiles(names, *dir) {
		raw, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			return xerrors.Wrapf(err, "%s の読み取り", path)
		}
		scan := scanWorkflow(path, string(raw))
		if !scan.found {
			findings = append(findings, lintreport.Finding{File: path, Line: 1, Message: "jobs: が見つかりません"})
			continue
		}
		findings = append(findings, scan.findings...)
		jobs += scan.checkedJobs
		steps += scan.checkedSteps
		jf, n := judgeFindings(path, string(raw))
		findings = append(findings, jf...)
		judges += n
	}

	if jobs == 0 {
		return errNothingChecked
	}
	if judges == 0 {
		findings = append(findings, lintreport.Finding{File: *dir, Line: 1, Message: errNoJudge.Error()})
	}

	if len(findings) > 0 {
		fmt.Fprintf(out, "❌ actions-cutoff-lint: %d 件の違反\n\n", len(findings))
		fmt.Fprintln(out, lintreport.Format(findings))
		return xerrors.Newf("%d 件の違反", len(findings))
	}

	fmt.Fprintf(out, "✅ actions-cutoff-lint: job %d 件・コメント投稿ステップ %d 件・判定の step を持つ job %d 件を確認しました\n", jobs, steps, judges)
	return nil
}

type cutOffScan struct {
	found        bool
	findings     []lintreport.Finding
	checkedJobs  int
	checkedSteps int
}

// callsReusableWorkflow は reusable workflow を呼ぶ job かを返します。
//
// 呼び出し job には timeout-minutes を書けない（invalid key）ため、その検査から外します。
func callsReusableWorkflow(job workflow.Job) bool {
	for _, ln := range job.Lines {
		if jobLevelUses.MatchString(ln.Text) {
			return true
		}
	}
	return false
}

func hasJobTimeout(job workflow.Job) bool {
	for _, ln := range job.Lines {
		if jobLevelTimeout.MatchString(ln.Text) {
			return true
		}
	}
	return false
}

func callsCommentAction(step workflow.Step) bool {
	for _, ln := range step.Lines {
		if commentUse.MatchString(ln.Text) {
			return true
		}
	}
	return false
}

func scanWorkflow(file, source string) cutOffScan {
	split := workflow.SplitJobs(source)
	if !split.Found {
		return cutOffScan{found: false}
	}

	var findings []lintreport.Finding
	jobs, steps := 0, 0
	nodes := jobNodes(source)
	if nodes != nil {
		if line, what := yamlnode.Opaque(nodes); line != 0 {
			findings = append(findings, lintreport.Finding{File: file, Line: line, Message: what + "は使えません。コメント投稿ステップを1通りに読めません"})
		}
	}

	for _, job := range split.Jobs {
		if !callsReusableWorkflow(job) {
			jobs++
			if !hasJobTimeout(job) {
				findings = append(findings, lintreport.Finding{
					File: file, Line: job.Number,
					Message: fmt.Sprintf("job `%s` に timeout-minutes がありません（GitHub 既定の360分まで走ります）", job.ID),
				})
			}
		}

		more, n := scanComments(file, job, nodes)
		findings = append(findings, more...)
		steps += n
	}

	findings = append(findings, unreadJobs(file, split.Jobs, nodes)...)

	return cutOffScan{found: true, findings: findings, checkedJobs: jobs, checkedSteps: steps}
}

// scanComments は、job のコメント投稿ステップへの所見と、その件数を返します。nodes が nil（YAML として読めない）なら、行で数えた件数だけです。
func scanComments(file string, job workflow.Job, nodes *yaml.Node) ([]lintreport.Finding, int) {
	lines := 0
	for _, step := range workflow.SplitSteps(job) {
		if callsCommentAction(step) {
			lines++
		}
	}
	if nodes == nil {
		return nil, lines
	}
	var findings []lintreport.Finding
	comments := commentSteps(mapValue(nodes, job.ID))
	if len(comments) != lines {
		findings = append(findings, lintreport.Finding{
			File: file, Line: job.Number,
			Message: fmt.Sprintf("job `%s` の %s ステップを、行では %d 件、YAML では %d 件と読みました。uses: を1行の素の値で書いてください", job.ID, commentAction, lines, len(comments)),
		})
	}
	for _, step := range comments {
		findings = append(findings, checkCommentStep(file, job.ID, step)...)
	}
	if len(comments) > 0 {
		findings = append(findings, checkCommentJob(file, job, nodes)...)
	}
	return findings, len(comments)
}

// unreadJobs は、YAML には在るのに、行の読み取りが job と読まなかったものを違反にします。
func unreadJobs(file string, jobs []workflow.Job, nodes *yaml.Node) []lintreport.Finding {
	if nodes == nil {
		return nil
	}
	var findings []lintreport.Finding
	for i := 0; i+1 < len(nodes.Content); i += 2 {
		key := nodes.Content[i]
		if !slices.ContainsFunc(jobs, func(j workflow.Job) bool { return j.ID == key.Value }) {
			findings = append(findings, lintreport.Finding{
				File: file, Line: key.Line,
				Message: fmt.Sprintf("job `%s` の見出しを行で読めません。`  %s:` だけの行で書いてください", key.Value, key.Value),
			})
		}
	}
	return findings
}

// jobNodes は、workflow source の jobs: の mapping を返します。YAML として読めなければ nil で、その所見は [judgeFindings] が出す。
func jobNodes(source string) *yaml.Node {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(source), &doc); err != nil || len(doc.Content) == 0 {
		return nil
	}
	return mapValue(doc.Content[0], "jobs")
}

// commentSteps は、job の steps のうち、コメントを投稿するものを順に返します。
func commentSteps(job *yaml.Node) []*yaml.Node {
	steps := mapValue(job, "steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		return nil
	}
	var out []*yaml.Node
	for _, st := range steps.Content {
		if strings.TrimSpace(scalar(st, "uses")) == commentAction {
			out = append(out, st)
		}
	}
	return out
}

// checkCommentJob は、コメント投稿ステップを持つ job がほかの job を待つなら、待つ job が打ち切られた後にも走りうることと、その
// step の if: と同時に真になりうることを検査します。
func checkCommentJob(file string, job workflow.Job, jobs *yaml.Node) []lintreport.Finding {
	node := mapValue(jobs, job.ID)
	waits := mapValue(node, "needs")
	if waits == nil {
		return nil
	}
	line := job.Number
	if cond := mapValue(node, "if"); cond != nil {
		line = cond.Line
	}
	needs, ok := yamlnode.Needs(waits)
	if !ok {
		return []lintreport.Finding{{File: file, Line: waits.Line, Message: fmt.Sprintf("job `%s` の needs: を読めません。job の ID か、その並びで書いてください", job.ID)}}
	}
	problem := cutoffProblem(scalar(node, "if"), needs)
	if problem == "" {
		var findings []lintreport.Finding
		for _, step := range commentSteps(node) {
			stepIf := scalar(step, "if")
			if cutoffProblem(stepIf, nil) != "" {
				continue
			}
			if together := togetherProblem(scalar(node, "if"), stepIf, needs); together != "" {
				findings = append(findings, lintreport.Finding{
					File: file, Line: mapValue(step, "if").Line,
					Message: fmt.Sprintf("job `%s` の %s ステップの if: を、job の if: と合わせると、打ち切りに到達すると言えません（%s）", job.ID, commentAction, together),
				})
			}
		}
		return findings
	}
	return []lintreport.Finding{{
		File: file, Line: line,
		Message: fmt.Sprintf("job `%s` は %s を使い、ほかの job を待つのに、job の if: が打ち切りに到達しません（%s。待つ job が落ちると、コメントごと skip されます）", job.ID, commentAction, problem),
	}}
}

func checkCommentStep(file, jobID string, step *yaml.Node) []lintreport.Finding {
	var findings []lintreport.Finding

	cond := mapValue(step, "if")
	if cond == nil {
		findings = append(findings, lintreport.Finding{
			File: file, Line: step.Line,
			Message: fmt.Sprintf("job `%s` の %s ステップに if: がありません（暗黙の success() で打ち切り時に skip されます）", jobID, commentAction),
		})
	} else if problem := cutoffProblem(scalar(step, "if"), nil); problem != "" {
		findings = append(findings, lintreport.Finding{
			File: file, Line: cond.Line,
			Message: fmt.Sprintf("job `%s` の %s ステップの if: が打ち切りに到達しません（%s）", jobID, commentAction, problem),
		})
	}

	with := mapValue(step, "with")
	title := mapValue(with, "title")
	switch {
	case title == nil:
		findings = append(findings, lintreport.Finding{
			File: file, Line: step.Line,
			Message: fmt.Sprintf("job `%s` の %s ステップに title: がありません（本文だけ書きかけで残った打ち切りを見出しで区別できません）", jobID, commentAction),
		})
	case !cutOffHeading.MatchString(scalar(with, "title")):
		findings = append(findings, lintreport.Finding{
			File: file, Line: title.Line,
			Message: fmt.Sprintf("job `%s` の %s ステップの title: に打ち切り時の見出しがありません（`${{ steps.X.outputs.title || '## ⚠️ …: CUT OFF (no result produced)' }}` の形にしてください）", jobID, commentAction),
		})
	}

	return findings
}
