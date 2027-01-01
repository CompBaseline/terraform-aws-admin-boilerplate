package main

import (
	_ "embed"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/cientry"
	"scripts/lib/egressdecl"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

const (
	// auditConfig は、GuardDuty の受けと管理アカウントの Config を足す段。auditReader は、証跡の読み手を足す段。
	auditConfig = "config"
	auditReader = "reader"
	// auditLedger は、運用の台帳を log-archive に置く段。auditLedgerKey は、各 env に台帳の鍵を引かせ、立ち上げを終える段。
	auditLedger    = "ledger"
	auditLedgerKey = "ledger-key"

	baselineClass = "aws-baseline"
)

var (
	//go:embed templates/audit-config-unconfirmed.txt
	auditConfigText string
	//go:embed templates/audit-reader-unconfirmed.txt
	auditReaderText string
	//go:embed templates/audit-ledger-unconfirmed.txt
	auditLedgerText string
	//go:embed templates/audit-ledger-key-unconfirmed.txt
	auditLedgerKeyText string

	regionName    = regexp.MustCompile(`^[a-z]{2}(?:-[a-z]+)+-[0-9]$`)
	detectorLine  = regexp.MustCompile(`^\s*"([a-z]{2}(?:-[a-z]+)+-[0-9])"\s*=\s*"([0-9a-f]{32})"\s*$`)
	detectorsAt   = append(slices.Clone(findingGroup.cuts[0].path), "detectors")
	detectorValue = regexp.MustCompile(`= "[0-9a-f]{32}"`)
	findingARNs   = []string{"policy_plan", "guardduty_wiring", "source_arns"}
	baselineSkip  = []string{rootDeclKey, "required_callers", baselineUsecase, "except"}

	// auditStarts は、監査の段ごとの、始める前の木の形です。段の名前の一覧も、これが持つ。
	auditStarts = map[string]auditStart{
		auditConfig:    {last: cientry.LedgerEnv, held: auditGroups, text: auditConfigText},
		auditReader:    {last: securityEnv, held: []auditGroup{readerGroup, ledgerGroup}, config: true, text: auditReaderText},
		auditLedger:    {last: promotionEnv, held: []auditGroup{ledgerGroup}, config: true, text: auditLedgerText},
		auditLedgerKey: {last: promotionEnv, config: true, text: auditLedgerKeyText},
	}
)

// auditStart は、監査の段を始める前の木の形です。
type auditStart struct {
	// last は、片付けまでを終えている最後の env。
	last string
	// held は、log-archive の workload root がまだ外しているもの。
	held []auditGroup
	// config は、管理アカウントが account-baseline を呼ぶか。
	config bool
	text   string
}

type auditOptions struct {
	step, complete, detectors string
	dry, confirmed            bool
}

func auditArgs(args []string) (auditOptions, error) {
	var o auditOptions

	fset := flag.NewFlagSet("audit", flag.ContinueOnError)
	fset.SetOutput(io.Discard)
	fset.StringVar(&o.step, "step", "", "")
	fset.StringVar(&o.complete, "complete", "", "")
	fset.StringVar(&o.detectors, "detectors", "", "")
	fset.BoolVar(&o.dry, "dry-run", false, "")
	fset.BoolVar(&o.confirmed, "confirmed", false, "")

	if err := fset.Parse(args); err != nil || fset.NArg() != 0 {
		return auditOptions{}, errUsage
	}

	if _, ok := auditStarts[o.step]; !ok {
		return auditOptions{}, xerrors.Wrapf(errUsage, "監査の段 %q はありません（%s のどれかです）", o.step, strings.Join(slices.Sorted(maps.Keys(auditStarts)), "・"))
	}

	if (o.detectors != "") != (o.step == auditConfig) {
		return auditOptions{}, xerrors.Wrapf(errUsage, "-detectors は、監査の段 %s で要り、ほかでは使いません", auditConfig)
	}

	return o, nil
}

// runAudit は、env の段と段の間に要る、監査の配線の変更を作業ツリーに書きます。
func runAudit(root string, git gitFunc, o auditOptions, w io.Writer) error {
	t, err := openTree(root, git)
	if err != nil {
		return err
	}

	complete, err := findComplete(t, o.complete)
	if err != nil {
		return err
	}

	if err := readyToWire(t, o.step); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(w, "完成の木: %s\n", complete)

	if err := printAuditConfirmations(t, o.step, w); err != nil {
		return err
	}

	if !o.confirmed && !o.dry {
		return errUnconfirmed
	}

	if err := wireAudit(t, o, complete); err != nil {
		return err
	}

	t.report(w)

	if o.dry {
		_, _ = fmt.Fprintln(w, "ℹ️ 計画だけを出しました。何も書いていません")

		return nil
	}

	if err := t.write(); err != nil {
		return xerrors.Join(errWrite, err, xerrors.New(restoreFailed))
	}

	_, _ = fmt.Fprintf(w, "✅ 監査の段 %s の変更を作りました。%s\n", o.step, restoreFailed)

	return nil
}

func printAuditConfirmations(t *tree, step string, w io.Writer) error {
	text := auditStarts[step].text

	// まだ置いていない env の行は、宣言に無い。文が名指すものだけを引く。
	envs := append([]string{managementEnv, cientry.LedgerEnv}, slices.DeleteFunc(slices.Clone(placementOrder), func(env string) bool {
		return env == cientry.LedgerEnv || !strings.Contains(text, "{"+env+"}")
	})...)

	branches, err := deployBranches(t, envs)
	if err != nil {
		return err
	}

	names := map[string]string{"vault": branches[1], "record": recordFile}
	for i, env := range envs {
		names[env] = branches[i]
	}

	_, _ = fmt.Fprint(w, fill(text, names))

	return nil
}

// readyToWire は、監査の段 step を始められる木かを確かめます。始められなければ errNotReady で、足りないものをまとめて名指します。
func readyToWire(t *tree, step string) error {
	main, err := t.read(adminIdentity)
	if err != nil {
		return err
	}

	if _, err := bootstrappingRange(main); err != nil {
		return err
	}

	envs, err := pendingenvs.Read(os.ReadFile, os.ReadDir, t.root)
	if err != nil {
		return err
	}

	placed, bad := placedMembers(t, envs)

	start := auditStarts[step]
	last := start.last

	// 1つ前の env の片付けまでが済み、その次の env はまだ無い。
	if i := slices.Index(placementOrder, last); !slices.Contains(placed, last) {
		bad = append(bad, last+" の root がそろっていません。段5 までを先に終えてください")
	} else if slices.ContainsFunc(placed, func(env string) bool { return slices.Index(placementOrder, env) > i }) {
		bad = append(bad, last+" より後の env の root が既に在ります")
	}

	if last == promotionEnv && len(envs.Pending) != 0 {
		bad = append(bad, "まだ置いていない env が在ります（pending_envs: "+strings.Join(envs.Pending, ", ")+"）")
	}

	return allClear(t, "", bad, []func(*tree, string) ([]string, error){
		func(t *tree, _ string) ([]string, error) {
			// 比べるファイルが無い。無いことは、上で名指している。
			if !slices.Contains(placed, cientry.LedgerEnv) {
				return nil, nil
			}

			return heldProblems(t, start.held, start.config)
		}, leftovers,
	})
}

// placementOrder は、env を足す順です。dev と stg の間に順はありません。
var placementOrder = []string{cientry.LedgerEnv, securityEnv, "dev", "stg", promotionEnv}

// heldProblems は、log-archive の workload root が外しているものがちょうど held で、管理アカウントが account-baseline を呼ぶかが config の
// とおりであることを確かめます。
func heldProblems(t *tree, held []auditGroup, config bool) ([]string, error) {
	now, err := withheldGroups(t.read)
	if err != nil {
		return nil, err
	}

	var bad []string

	for _, g := range auditGroups {
		same := func(o auditGroup) bool { return o.name == g.name }

		switch got := slices.ContainsFunc(now, same); {
		case got && !slices.ContainsFunc(held, same):
			bad = append(bad, fmt.Sprintf("%s に、%sがまだありません%s", ledgerMain, g.name, g.hint()))
		case !got && slices.ContainsFunc(held, same):
			bad = append(bad, fmt.Sprintf("%s に、%sが既に在ります", ledgerMain, g.name))
		}

		torn, err := g.torn(t, !slices.ContainsFunc(now, same))
		if err != nil {
			return nil, err
		}

		bad = append(bad, torn...)
	}

	main, err := t.read(adminMain)
	if err != nil {
		return nil, err
	}

	calls, err := hasSegment(main, "module account_baseline")
	if err != nil {
		return nil, xerrors.Wrap(err, adminMain)
	}

	if calls != config {
		bad = append(bad, fmt.Sprintf("%s が %s を呼ぶか（%t）が、この段の前の形（%t）と違います", adminMain, baselineUsecase, calls, config))
	}

	return bad, nil
}

func (g auditGroup) hint() string {
	return "。make setup-audit-tree STEP=" + g.step + " を先に終えてください"
}

// auditProblems は、env を足す前に済ませる監査の段が、木に在ることを確かめます。
func auditProblems(t *tree, env string) ([]string, error) {
	switch {
	case env == cientry.LedgerEnv:
		return nil, nil
	case !t.has(ledgerMain):
		return []string{ledgerMain + " がありません"}, nil
	case env == securityEnv:
		return heldProblems(t, []auditGroup{readerGroup, ledgerGroup}, true)
	default:
		return heldProblems(t, []auditGroup{ledgerGroup}, true)
	}
}

func wireAudit(t *tree, o auditOptions, complete string) error {
	switch o.step {
	case auditReader:
		return restoreAudit(t, complete, []auditGroup{readerGroup})
	case auditLedger:
		if err := restoreAudit(t, complete, []auditGroup{ledgerGroup}); err != nil {
			return err
		}

		// 次の段が通らない木に台帳を置くと、鍵を引けないまま立ち上げが止まる。
		return finishBringUp(t.clone())
	case auditLedgerKey:
		return finishBringUp(t)
	}

	ids, err := readDetectors(o.detectors)
	if err != nil {
		return err
	}

	if err := restoreAudit(t, complete, []auditGroup{findingGroup}); err != nil {
		return err
	}

	if err := editIfChanged(t, ledgerMain, func(s string) (string, error) { return setDetectors(s, ids) }); err != nil {
		return err
	}

	if err := editIfChanged(t, policyDeclFile, func(s string) (string, error) { return setFindingARNs(s, ids) }); err != nil {
		return err
	}

	return restoreConfig(t, complete)
}

// finishBringUp は、各 env の identity root に台帳の鍵を引かせ、拒否を確かめる時点を戻し、完成の木の記録を消します。その後の木から、開始の木が
// 外すものを1つずつ外せなければ、立ち上げで戻し損ねたものが在るので、その誤りを返します。人が立ち上げの間に変えた中身は、比べません。
func finishBringUp(t *tree) error {
	if err := editLedgerLookup(t, append([]string{managementEnv}, placementOrder...), true); err != nil {
		return err
	}

	if err := editRegistry(t, deniedLater, deniedAlways); err != nil {
		return err
	}

	if err := t.remove(recordFile); err != nil {
		return err
	}

	all, err := newScope("")
	if err != nil {
		return err
	}

	return xerrors.Wrap(takeApart(t.clone(), all), "この段の後の木が、完成の木の形になりません")
}

// editIfChanged は、f が file を変えるときだけ木に載せます。組織の値が、完成の木の値と同じことも在る。
func editIfChanged(t *tree, file string, f func(string) (string, error)) error {
	before, err := t.read(file)
	if err != nil {
		return err
	}

	after, err := f(before)
	if err != nil {
		return xerrors.Wrap(err, file)
	}

	if after == before {
		return nil
	}

	return t.edit(file, func(string) (string, error) { return after, nil })
}

// readDetectors は、setup-security-tooling-detectors の出した、リージョンと detector の ID の行だけのファイルを読みます。誤りには、行の番号だけを
// 出し、中身を出しません。
func readDetectors(file string) (map[string]string, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // 人が渡す、読むだけのファイル
	if err != nil {
		return nil, xerrors.Join(errUsage, err)
	}

	out := map[string]string{}
	n := 0

	for line := range strings.Lines(string(raw)) {
		n++

		if strings.TrimSpace(line) == "" {
			continue
		}

		m := detectorLine.FindStringSubmatch(strings.TrimRight(line, "\r\n"))
		if m == nil {
			return nil, xerrors.Wrapf(errUsage, "-detectors の %d 行目が、\"<リージョン>\" = \"<小文字の16進32桁>\" の形ではありません", n)
		}

		if _, ok := out[m[1]]; ok {
			return nil, xerrors.Wrapf(errUsage, "-detectors の %d 行目のリージョンが、2回目です", n)
		}

		// 別のリージョンの行を写し間違えた形。detector の ID はリージョンごとに違う。
		if slices.Contains(slices.Collect(maps.Values(out)), m[2]) {
			return nil, xerrors.Wrapf(errUsage, "-detectors の %d 行目の ID が、2回目です", n)
		}

		out[m[1]] = m[2]
	}

	if len(out) == 0 {
		return nil, xerrors.Wrap(errUsage, "-detectors に行がありません")
	}

	return out, nil
}

// sameRegions は、宣言のリージョンの組 got が、渡された ids のものとちょうど同じことを確かめます。
func sameRegions(got []string, ids map[string]string) error {
	if slices.ContainsFunc(got, func(r string) bool { return !regionName.MatchString(r) }) {
		return xerrors.Wrap(errShape, "detector の宣言に、リージョンの名前でない値が在ります")
	}

	got, want := slices.Sorted(slices.Values(got)), slices.Sorted(maps.Keys(ids))
	if !slices.Equal(got, want) {
		return xerrors.Wrapf(errUsage, "-detectors のリージョン（%s）が、使うリージョン（%s）と違います", strings.Join(want, "・"), strings.Join(got, "・"))
	}

	return nil
}

// setDetectors は、log-archive の workload root の detector の ID を ids に替えます。
func setDetectors(src string, ids map[string]string) (string, error) {
	rows, _, err := segmentsIn(src, detectorsAt)
	if err != nil {
		return "", err
	}

	regions := make([]string, 0, len(rows))
	for _, row := range rows {
		regions = append(regions, strings.Trim(row.names[0], `"`))
	}

	if err := sameRegions(regions, ids); err != nil {
		return "", err
	}

	for i, row := range slices.Backward(rows) {
		value := regexp.MustCompile(`(?m)^(\s*"` + regexp.QuoteMeta(regions[i]) + `"\s*=\s*)"[^"$%]*"`)
		text := src[row.start:row.end]

		if len(value.FindAllString(text, -1)) != 1 {
			return "", xerrors.Wrapf(errShape, "%s の detector の ID が、文字列の値ではありません", regions[i])
		}

		src = src[:row.start] + value.ReplaceAllString(text, `${1}"`+ids[regions[i]]+`"`) + src[row.end:]
	}

	return src, nil
}

// setFindingARNs は、Policy の宣言の、finding を書く detector の ARN の ID を ids に替えます。アカウントは mock の値なので変えません。
func setFindingARNs(src string, ids map[string]string) (string, error) {
	kids, _, err := children(src, findingARNs...)
	if err != nil {
		return "", err
	}

	const (
		regionField = 3
		fields      = 6
	)

	regions := make([]string, 0, len(kids))

	for _, k := range slices.Backward(kids) {
		arn := strings.Split(strings.Trim(src[k.value:k.end], `"`), ":")
		if len(arn) != fields || !strings.HasPrefix(arn[fields-1], "detector/") {
			return "", xerrors.Wrapf(errShape, "%s の行が、detector の ARN ではありません", strings.Join(findingARNs, "."))
		}

		regions = append(regions, arn[regionField])
		arn[fields-1] = "detector/" + ids[arn[regionField]]
		src = src[:k.value] + `"` + strings.Join(arn, ":") + `"` + src[k.end:]
	}

	return src, sameRegions(regions, ids)
}

// restoreConfig は、管理アカウントの account-baseline の呼び出しと、それだけが使うもの、その job の宛先を、完成の木のとおりに戻します。
func restoreConfig(t *tree, complete string) error {
	files := map[string][]block{adminMain: baselineBlocks, adminOutputs: {{kind: "output", labels: []string{"config_delivery"}}}}

	kept, err := completeEntries(t, complete, adminTests)
	if err != nil {
		return err
	}

	// 開始の木の後に人が足したテストには、戻すものが無い。
	for _, f := range kept {
		if f != baselineTest && strings.HasSuffix(f, ".tftest.hcl") && t.has(f) {
			files[f] = baselineOverrides
		}
	}

	for _, f := range slices.Sorted(maps.Keys(files)) {
		from, err := completeFile(t, complete, f)
		if err != nil {
			return err
		}

		if err := t.edit(f, func(s string) (string, error) {
			for _, b := range files[f] {
				if s, err = pasteSegment(s, from, b.segment()); err != nil {
					return "", err
				}
			}

			return s, nil
		}); err != nil {
			return err
		}
	}

	body, err := completeFile(t, complete, baselineTest)
	if err != nil {
		return err
	}

	if err := t.create(baselineTest, body); err != nil {
		return err
	}

	if err := t.edit(pendingenvs.DeclFile, func(s string) (string, error) {
		return swapValue(s, fmt.Sprintf("[%q]", keptEnv), "[]", true, baselineSkip...)
	}); err != nil {
		return err
	}

	from, err := completeFile(t, complete, egressdecl.File)
	if err != nil {
		return err
	}

	if err := t.edit(egressdecl.File, func(s string) (string, error) { return restoreBaselineClass(s, from) }); err != nil {
		return err
	}

	// 使う型の宛先が宣言に無ければ、ここで落ちる。
	_, err = usedTypes(t, []string{keptEnv})

	return err
}

// segment は、b を [pasteSegment] で指す名前です。無名の locals は、持つ項目の1つで指します。
func (b block) segment() string {
	if b.kind == "locals" {
		return "locals." + b.attrs[0]
	}

	return strings.TrimSpace(strings.Join(append([]string{b.kind}, b.labels...), " ") + " " + b.target)
}

// restoreBaselineClass は、管理アカウントの workload root の job に、account-baseline の宛先のクラスを、完成の木の並びで戻します。
func restoreBaselineClass(src, complete string) (string, error) {
	for _, s := range []string{src, complete} {
		if err := checkSections(s); err != nil {
			return "", err
		}
	}

	head, parts := splitParts(src)
	_, from := splitParts(complete)

	root := partIndex(parts, "root", "env/"+keptEnv)
	if root < 0 {
		return "", xerrors.Wrapf(errShape, "egress の宣言に root env/%s の表がありません", keptEnv)
	}

	n := 0

	for _, job := range parts[root].list("jobs") {
		at, was := jobPart(parts, job), jobPart(from, job)
		if at < 0 || was < 0 {
			continue
		}

		now, all := parts[at].list("classes"), from[was].list("classes")
		if slices.Contains(now, baselineClass) || !slices.Contains(all, baselineClass) {
			continue
		}

		if err := parts[at].setList("classes", withBaseline(now, all)); err != nil {
			return "", err
		}

		n++
	}

	if n == 0 {
		return "", xerrors.Wrapf(errShape, "%s を戻す job がありません", baselineClass)
	}

	return joinParts(head, parts), nil
}

// withBaseline は、宛先のクラス now に baselineClass を、完成の木 all の並びで足します。開始の木の後に人が変えた宛先は、残します。
func withBaseline(now, all []string) []string {
	out := slices.DeleteFunc(slices.Clone(all), func(c string) bool { return c != baselineClass && !slices.Contains(now, c) })

	for _, c := range now {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}

	return out
}
