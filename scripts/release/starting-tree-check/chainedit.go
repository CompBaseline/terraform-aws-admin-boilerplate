package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/xerrors"
)

// values は、利用者ごとに違う値です。
type values struct {
	owner     [4]string
	slack     [2]string
	detectors []string
	regions   []string
}

var (
	ownerBlock = regexp.MustCompile(`(owner *= )"([^"]*)"(\n *owner_id *= )"([^"]*)"(\n *repository *= )"([^"]*)"(\n *repository_id *= )"([^"]*)"`)

	slackBlock = regexp.MustCompile(`(?m)^([ \t]*slack *= \{ *team_id *= )"([^"]*)"(, *channel_id *= )"([^"]*)"`)

	executorLocal = regexp.MustCompile(`(bootstrap_executor_user_name *= )"[^"]*"`)
	executorDecl  = regexp.MustCompile(`("bootstrap_executor_user_name": )"[^"]*"`)
	centerLocal   = regexp.MustCompile(`(identity_center_enabled *= )false`)

	creatingMark  = regexp.MustCompile(`,\s*"creating": \{[^{}]*\}`)
	bringingMark  = regexp.MustCompile(`,\s*"bringing_up": true`)
	approversMark = regexp.MustCompile(`,\s*"bringing_up_reviewers": \[[^\]]*\]`)
	ownerRow      = regexp.MustCompile(`(?m)^[^#\n].*$`)
	codeOwner     = regexp.MustCompile(`@\S+`)
)

// exampleOwner は、管理のリポジトリの例の値です。starting-tree.yaml の段ごとの行と同じ値にします。
var exampleOwner = [4]string{"example-org", "1234567", "example-admin", "7654321"}

// exampleSlack は、管理アカウントの Slack の宛先の例の値です。
var exampleSlack = [2]string{"T00EXAMPLE0", "C00EXAMPLE0"}

// valuesOf は、完成の木 t の値と、それを替える例の値を返します。
func valuesOf(t tree) (origin, user values, err error) {
	m := ownerBlock.FindStringSubmatch(t[identityFile])
	if m == nil {
		return values{}, values{}, xerrors.Wrapf(errChain, "%s に、管理のリポジトリの値がありません", identityFile)
	}

	origin.owner = [4]string{m[2], m[4], m[6], m[8]}
	user.owner = exampleOwner

	to := slackBlock.FindAllStringSubmatch(t[adminMainFile], -1)
	if len(to) != 1 {
		return values{}, values{}, xerrors.Wrapf(errChain, "%s の Slack の宛先が1つではありません（%d 個）", adminMainFile, len(to))
	}

	origin.slack, user.slack = [2]string{to[0][2], to[0][4]}, exampleSlack

	var policy struct {
		Plan struct {
			Wiring struct {
				ARNs []string `json:"source_arns"`
			} `json:"guardduty_wiring"`
		} `json:"policy_plan"`
	}
	if err := json.Unmarshal([]byte(t[policyDeclFile]), &policy); err != nil {
		return values{}, values{}, xerrors.Wrapf(errChain, "%s: 読めません: %v", policyDeclFile, err)
	}

	for i, arn := range policy.Plan.Wiring.ARNs {
		d := detectorARN.FindStringSubmatch(arn)
		if d == nil {
			return values{}, values{}, xerrors.Wrapf(errChain, "%s の detector の ARN を読めません: %q", policyDeclFile, arn)
		}

		origin.regions, origin.detectors = append(origin.regions, d[1]), append(origin.detectors, d[3])
		user.detectors = append(user.detectors, fmt.Sprintf("%032x", i+1))
	}

	if len(origin.detectors) == 0 {
		return values{}, values{}, xerrors.Wrapf(errChain, "%s に detector がありません", policyDeclFile)
	}

	user.regions = origin.regions

	return origin, user, nil
}

// to は、v の値を other の値へ替える置き換えを返します。
func (v values) to(other values, owner, detectors bool) func(string) string {
	pairs := make([]string, 0, 4*len(v.detectors))

	if detectors {
		for i, id := range v.detectors {
			pairs = append(pairs, `"`+id+`"`, `"`+other.detectors[i]+`"`, `:detector/`+id+`"`, `:detector/`+other.detectors[i]+`"`)
		}
	}

	ids := strings.NewReplacer(pairs...)

	return func(src string) string {
		if owner {
			src = ownerBlock.ReplaceAllStringFunc(src, func(block string) string {
				m := ownerBlock.FindStringSubmatch(block)
				if ownerOf(m) != v.owner {
					return block
				}

				o := other.owner

				return m[1] + strconv.Quote(o[0]) + m[3] + strconv.Quote(o[1]) + m[5] + strconv.Quote(o[2]) + m[7] + strconv.Quote(o[3])
			})
		}

		return ids.Replace(src)
	}
}

func ownerOf(m []string) [4]string { return [4]string{m[2], m[4], m[6], m[8]} }

// toSlack は、v の Slack の宛先を other のものへ替える置き換えを返します。
func (v values) toSlack(other values) func(string) string {
	return func(src string) string {
		if !v.sendsTo(src) {
			return src
		}

		return slackBlock.ReplaceAllString(src, `${1}"`+other.slack[0]+`"${3}"`+other.slack[1]+`"`)
	}
}

// sendsTo は、src の Slack の宛先が1つだけ在り、v のものかです。2つ在ると、片方の違いを隠したまま置き換えます。
func (v values) sendsTo(src string) bool {
	m := slackBlock.FindAllStringSubmatch(src, -1)

	return len(m) == 1 && [2]string{m[0][2], m[0][4]} == v.slack
}

// mixed は、ファイル f の管理のリポジトリの値のうち、v のものにほかの値が混ざった組を名指します。
func (v values) mixed(f, src string) []string {
	var out []string

	for _, m := range ownerBlock.FindAllStringSubmatch(src, -1) {
		if got := ownerOf(m); got != v.owner && (got[2] == v.owner[2] || got[3] == v.owner[3]) {
			out = append(out, fmt.Sprintf("%s の管理のリポジトリの値に、ほかの値が混ざっています: %s", f, strings.Join(got[:], "・")))
		}
	}

	return out
}

// remains は、木 t に残る v の値と、user の値に混ざったほかの値です。道具が、利用者の値を完成の木の値で上書きしたことを見つけます。
func (v values) remains(t tree, user values, owner, detectors bool) []string {
	var bad, old []string

	if owner {
		old = append(old, v.owner[2])
	}

	if detectors {
		old = append(old, v.detectors...)
	}

	for f, src := range t {
		if !holdsValues(f) {
			continue
		}

		if owner {
			bad = append(bad, user.mixed(f, src)...)
		}

		for _, id := range old {
			if strings.Contains(src, `"`+id+`"`) || strings.Contains(src, ":detector/"+id) {
				bad = append(bad, fmt.Sprintf("%s に、元の完成の木の値が在ります: %s", f, id))
			}
		}
	}

	slices.Sort(bad)

	return bad
}

func holdsValues(f string) bool {
	return f == policyDeclFile || strings.HasPrefix(f, "env/") && strings.HasSuffix(f, ".tf")
}

func valueFiles(dir string) ([]string, error) {
	files := []string{policyDeclFile}

	err := filepath.WalkDir(filepath.Join(dir, "env"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(dir, p)
		if err == nil && d.Type().IsRegular() && holdsValues(filepath.ToSlash(rel)) {
			files = append(files, rel)
		}

		return err
	})
	if err != nil {
		return nil, xerrors.Join(errChain, err)
	}

	return files, nil
}

// apply は、変更 s を clone の作業ツリーに作ります。
func (c *chain) apply(s chainStep) error {
	audit := func(step string, more ...string) error {
		return c.make(slices.Concat([]string{"setup-audit-tree", "STEP=" + step, "CONFIRMED=1"}, more)...)
	}

	switch s.op {
	case opOwners:
		return c.edit(ownersFile, func(src string) string {
			return ownerRow.ReplaceAllStringFunc(src, func(row string) string { return codeOwner.ReplaceAllString(row, chainOwner) })
		})
	case opStart:
		return c.make("starting-tree-placed", "KEEP=")
	case opNotes:
		return pruneNotes(c.dir)
	case opValues:
		if err := c.make("starting-tree-bring-up-values"); err != nil {
			return err
		}

		return c.replaceValues()
	case opSlack:
		return c.edit(adminMainFile, c.origin.toSlack(c.user))
	case opExecutor:
		if err := c.edit(identityFile, func(src string) string { return executorLocal.ReplaceAllString(src, "${1}null") }); err != nil {
			return err
		}

		return c.edit(policyDeclFile, func(src string) string { return executorDecl.ReplaceAllString(src, "${1}null") })
	case opCenter:
		return c.edit(identityFile, func(src string) string { return centerLocal.ReplaceAllString(src, "${1}true") })
	case opCreating:
		return c.edit(policyDeclFile, func(src string) string { return creatingMark.ReplaceAllString(src, "") })
	case opMark:
		return c.unmark(branchesFile, bringingMark)
	case opApprovers:
		return c.unmark(environmentsFile, approversMark)
	case opConfig:
		if err := c.writeDetectors(); err != nil {
			return err
		}

		return audit("config", "DETECTORS_FILE="+detectorFile)
	case opReader:
		return audit("reader")
	case opLedger:
		return audit("ledger")
	case opLedgerKey:
		return audit("ledger-key")
	}

	stage, ok := strings.CutPrefix(s.op, "段")
	if !ok {
		return xerrors.Wrapf(errChain, "知らない操作です: %s", s.op)
	}

	args := []string{"setup-member-tree", "ENV=" + s.env, "STAGE=" + stage}
	// 最初の env の段1 には確かめることが無く、確かめを飛ばす指定を渡さずに通る。
	if s.env != logArchive || stage != "1" {
		args = append(args, "CONFIRMED=1")
	}
	// 予告を通らない文の宣言は、prd だけに在る。
	if s.env == "prd" && stage == "4" {
		args = append(args, "ISSUE=1")
	}

	return c.make(args...)
}

// edit は、人が手で直す変更を file に当てます。変わらなければ、直す所が無いので errChain です。
func (c *chain) edit(file string, swap func(string) string) error {
	src, err := os.ReadFile(filepath.Join(c.dir, file)) //nolint:gosec // 自分が作った clone の下だけを読む
	if err != nil {
		return xerrors.Join(errChain, err)
	}

	if swap(string(src)) == string(src) {
		return xerrors.Wrapf(errChain, "%s に、直す所がありません", file)
	}

	return rewriteFile(filepath.Join(c.dir, file), swap)
}

// unmark は、file から mark を外し、生成物を作り直します。
func (c *chain) unmark(file string, mark *regexp.Regexp) error {
	if err := c.edit(file, func(src string) string { return mark.ReplaceAllString(src, "") }); err != nil {
		return err
	}

	return c.make("starting-tree-regenerate")
}

func (c *chain) replaceValues() error {
	return c.edit(identityFile, c.origin.to(c.user, true, false))
}

func (c *chain) writeDetectors() error {
	var b strings.Builder
	for i, region := range c.user.regions {
		fmt.Fprintf(&b, "%q = %q\n", region, c.user.detectors[i])
	}

	file := filepath.Join(c.dir, detectorFile)
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return xerrors.Join(errChain, err)
	}

	if err := os.WriteFile(file, []byte(b.String()), 0o600); err != nil {
		return xerrors.Join(errChain, err)
	}

	return nil
}

// pruneNotes は、repo-setup の prune-release-notes と同じものを dir から消します。
func pruneNotes(dir string) error {
	entries, err := os.ReadDir(filepath.Join(dir, notesDir))
	if err != nil {
		return xerrors.Join(errChain, err)
	}

	for _, e := range entries {
		if e.IsDir() || e.Name() == "README.md" || e.Name() == "v0.0.0.md" {
			continue
		}

		if err := os.Remove(filepath.Join(dir, notesDir, e.Name())); err != nil {
			return xerrors.Join(errChain, err)
		}
	}

	return nil
}
