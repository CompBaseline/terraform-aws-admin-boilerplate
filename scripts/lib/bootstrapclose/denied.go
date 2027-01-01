package bootstrapclose

import (
	"encoding/json"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"scripts/lib/xerrors"
)

// PlanDeclFile は、アカウントと SCP の address の宣言の、リポジトリ直下からの位置。
const PlanDeclFile = "conftest/plan/decl.json"

const (
	denyPolicy     = "deny-bootstrap-role"
	attachmentType = "aws_organizations_policy_attachment"
)

// ErrDenied は、強い role（OrganizationAccountAccessRole）を拒む SCP が、立ち上げを閉じたメンバーに付いていないか、
// plan がその付けを外すこと。
var ErrDenied = xerrors.New("❌ 立ち上げを閉じたメンバーに、OrganizationAccountAccessRole を拒む SCP が付いていません")

// CheckDenied は、管理アカウントの identity root の plan（JSON）で、立ち上げを閉じ終えたメンバーのどれにも、強い role を
// 拒む SCP が既に付いていて、plan の後も付いたままか、plan がその付け直しであることを確かめる。閉じ終えた
// メンバーは、identity root を持ち、管理アカウントの identity root に一時の module も removed block も残らない env。
// ほかの変更と一緒の付け直しは、removed block が在る間だけ、付けをどのメンバーからも外さない plan に限って通す。閉じる途中の
// 変更は、付け直しと分けて当てられない。removed block が無ければ通さない —— 付いていないまま次の env を開けてしまう。
// 返す文と誤りは env と件数だけを持つ。
func CheckDenied(fsys fs.FS, plan []byte, d Decl) ([]string, error) {
	envs, err := memberEnvs(fsys, d.ManagementEnv)
	if err != nil {
		return nil, err
	}
	open, err := NotStarted(fsys, d)
	if err != nil {
		return nil, err
	}
	closed := slices.DeleteFunc(slices.Clone(envs), func(e string) bool { return slices.Contains(open, e) })
	at, err := readAttachments(fsys, plan, closed)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, env := range closed {
		if a := at.held[env]; len(a) != 1 || !a[0] {
			missing = append(missing, env)
		}
	}
	lines := []string{"立ち上げを閉じたメンバー " + strconv.Itoa(len(closed)) + " 件のうち、" + denyPolicy + " が付いていないもの " + strconv.Itoa(len(missing)) +
		" 件（identity root を持つメンバー " + strconv.Itoa(len(envs)) + " 件、立ち上げの途中 " + strconv.Itoa(len(open)) + " 件）"}
	if len(missing) == 0 {
		return lines, nil
	}
	if at.onlyReattaches(missing) {
		return append(lines, denyPolicy+" を付け直すメンバー: "+strings.Join(missing, "・")+"（この plan の変更は、その付けの作成 "+strconv.Itoa(len(missing))+" 件だけ）"), nil
	}
	closing, err := reattachesWhileClosing(fsys, plan, d, envs, at, missing)
	if err != nil {
		return lines, err
	}
	if closing {
		return append(lines, denyPolicy+" を付け直すメンバー: "+strings.Join(missing, "・")+"（removed block が在るので、閉じる途中のほかの変更と一緒に通す）"), nil
	}

	return lines, xerrors.Wrapf(ErrDenied, "%s。plan の変更が %s の付けの作成だけになる Pull Request で、先に付け直してください", strings.Join(missing, "・"), denyPolicy)
}

// reattachesWhileClosing は、管理アカウントの identity root に removed block が在り、plan が、missing と、閉じる途中のメンバーのうち付けの無い
// ものの全部へ denyPolicy を付け、envs のどれからも付けを外さないかを返す。次の env を同時に開く木は、root-check（RT603）が落とす。
func reattachesWhileClosing(fsys fs.FS, plan []byte, d Decl, envs []string, at attachments, missing []string) (bool, error) {
	targets, _, err := Read(fsys, d)
	if err != nil || len(targets) == 0 || !at.reattaches(missing) {
		return false, err
	}
	all, err := readAttachments(fsys, plan, envs)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(envs, func(e string) bool { return slices.Contains(all.held[e], false) }) {
		return false, nil
	}
	var bare []string
	for _, t := range targets {
		if len(all.held[t.Env]) == 0 && !slices.Contains(bare, t.Env) {
			bare = append(bare, t.Env)
		}
	}

	return len(bare) == 0 || all.reattaches(bare), nil
}

// CheckDeniedDelete は、管理アカウントの identity root の plan（JSON）が、identity root を持つメンバーから、強い role を拒む
// SCP の付けを外さないことを確かめる。立ち上げの途中のメンバーも見る —— 閉じた env を開き直すと、一時の module が戻って
// 付けが外れる。付けの作成は妨げない。返す文と誤りは env と件数だけを持つ。
func CheckDeniedDelete(fsys fs.FS, plan []byte, d Decl) ([]string, error) {
	envs, err := memberEnvs(fsys, d.ManagementEnv)
	if err != nil {
		return nil, err
	}
	at, err := readAttachments(fsys, plan, envs)
	if err != nil {
		return nil, err
	}
	var detached []string
	for _, env := range envs {
		if slices.Contains(at.held[env], false) {
			detached = append(detached, env)
		}
	}
	lines := []string{denyPolicy + " の付けを外すメンバー " + strconv.Itoa(len(detached)) + " 件（identity root を持つメンバー " + strconv.Itoa(len(envs)) + " 件）"}
	if len(detached) > 0 {
		return lines, xerrors.Wrapf(ErrDenied, "plan が %s の付けを外します。付けの key の名前を変えるだけなら moved block で移してください", strings.Join(detached, "・"))
	}

	return lines, nil
}

// actionNoOp は、変更の無い行の actions の値。
const actionNoOp = "no-op"

type idValues struct {
	ID       string `json:"id"`
	PolicyID string `json:"policy_id"`
	TargetID string `json:"target_id"`
}

type attachmentPlan struct {
	ResourceChanges []resourceChange `json:"resource_changes"`
	OutputChanges   map[string]struct {
		Actions []string `json:"actions"`
	} `json:"output_changes"`
	DeferredChanges   []json.RawMessage `json:"deferred_changes"`
	ActionInvocations []json.RawMessage `json:"action_invocations"`
}

type resourceChange struct {
	Address         string `json:"address"`
	PreviousAddress string `json:"previous_address"`
	Mode            string `json:"mode"`
	Type            string `json:"type"`
	// Deposed は、create_before_destroy の置き換えで残った古い実体の印。同じ address の行が2つになる。
	Deposed string `json:"deposed"`
	Change  struct {
		Actions []string  `json:"actions"`
		Before  *idValues `json:"before"`
		After   *idValues `json:"after"`
		// Importing は、取り込みなら null でない値。
		Importing json.RawMessage `json:"importing"`
	} `json:"change"`
}

// attachments は、plan と、その変更の前の ID、env ごとの denyPolicy の付けの行方。
type attachments struct {
	plan       attachmentPlan
	policyID   string
	accountIDs map[string]string
	// held は、plan の前から付いている付けごとに、plan の後も付いたままか。
	held map[string][]bool
}

// readAttachments は、envs のアカウントへの denyPolicy の付けを plan から読む。付けは address でなく、変更の前の2つの ID で
// 探す —— address の key の名前が変わっても見失わない。
func readAttachments(fsys fs.FS, plan []byte, envs []string) (attachments, error) {
	at := attachments{accountIDs: map[string]string{}, held: map[string][]bool{}}
	if len(envs) == 0 {
		return at, nil
	}
	accounts, policy, err := readAddresses(fsys, envs)
	if err != nil {
		return attachments{}, err
	}
	if err := json.Unmarshal(plan, &at.plan); err != nil || at.plan.ResourceChanges == nil {
		return attachments{}, xerrors.Wrapf(ErrInput, "plan の JSON の resource_changes を読めません")
	}
	if at.policyID, err = at.plan.priorID(policy, denyPolicy); err != nil {
		return attachments{}, err
	}
	for _, env := range envs {
		if at.accountIDs[env], err = at.plan.priorID(accounts[env], env+" のアカウント"); err != nil {
			return attachments{}, err
		}
		at.held[env] = at.plan.attached(at.policyID, at.accountIDs[env])
	}

	return at, nil
}

// onlyReattaches は、plan の変更の全部が、envs のアカウントに denyPolicy を1つずつ付ける作成であるかを返す。
func (at attachments) onlyReattaches(envs []string) bool {
	if !at.plan.onlyResources() || !at.reattaches(envs) {
		return false
	}
	changed := 0
	for _, rc := range at.plan.ResourceChanges {
		if !rc.unchanged() {
			changed++
		}
	}

	return changed == len(envs)
}

// reattaches は、plan が、付けの無い envs のアカウントのそれぞれに denyPolicy をちょうど1つずつ付けるかを返す。ほかの変更は見ない。
func (at attachments) reattaches(envs []string) bool {
	if at.policyID == "" {
		return false
	}
	want := map[string]int{}
	for _, env := range envs {
		if at.accountIDs[env] == "" || len(at.held[env]) > 0 {
			return false
		}
		want[at.accountIDs[env]] = 0
	}
	if len(want) != len(envs) {
		return false
	}
	for _, rc := range at.plan.ResourceChanges {
		if !rc.attachesNew(at.policyID) {
			continue
		}
		if _, ok := want[rc.Change.After.TargetID]; ok {
			want[rc.Change.After.TargetID]++
		}
	}
	for _, n := range want {
		if n != 1 {
			return false
		}
	}

	return true
}

// onlyResources は、plan に、output の変更も、先送りの変更も、action の起動も無いかを返す。
func (p attachmentPlan) onlyResources() bool {
	for _, o := range p.OutputChanges {
		if !slices.Equal(o.Actions, []string{actionNoOp}) {
			return false
		}
	}

	return len(p.DeferredChanges) == 0 && len(p.ActionInvocations) == 0
}

// unchanged は、行が実環境も state の中の場所も変えないかを返す。data source の読み取りは変更でない。
func (rc resourceChange) unchanged() bool {
	if rc.relocated() || rc.Deposed != "" {
		return false
	}

	return slices.Equal(rc.Change.Actions, []string{actionNoOp}) || (rc.Mode == "data" && slices.Equal(rc.Change.Actions, []string{"read"}))
}

// relocated は、行が取り込みか、moved block による移動であるかを返す。
func (rc resourceChange) relocated() bool {
	return (len(rc.Change.Importing) > 0 && string(rc.Change.Importing) != "null") || (rc.PreviousAddress != "" && rc.PreviousAddress != rc.Address)
}

// attachesNew は、行が、policyID をどこかへ新しく付ける作成であるかを返す。
func (rc resourceChange) attachesNew(policyID string) bool {
	c := rc.Change

	return rc.Mode == "managed" && rc.Type == attachmentType && rc.Deposed == "" && !rc.relocated() &&
		slices.Equal(c.Actions, []string{"create"}) && c.Before == nil && c.After != nil && c.After.PolicyID == policyID
}

// readAddresses は、envs のアカウントと denyPolicy の address を宣言から読む。
func readAddresses(fsys fs.FS, envs []string) (map[string]string, string, error) {
	raw, err := fs.ReadFile(fsys, PlanDeclFile)
	if err != nil {
		return nil, "", xerrors.Wrapf(ErrInput, inputErrFormat, PlanDeclFile, err)
	}
	var v struct {
		PolicyPlan struct {
			OrganizationBaseline struct {
				Accounts map[string]struct {
					Address string `json:"address"`
				} `json:"accounts"`
				Policies map[string]string `json:"policies"`
			} `json:"organization_baseline"`
		} `json:"policy_plan"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, "", xerrors.Wrapf(ErrInput, inputErrFormat, PlanDeclFile, err)
	}
	decl := v.PolicyPlan.OrganizationBaseline
	if decl.Policies[denyPolicy] == "" {
		return nil, "", xerrors.Wrapf(ErrInput, "%s: organization_baseline.policies に %s がありません", PlanDeclFile, denyPolicy)
	}
	accounts := map[string]string{}
	for _, env := range envs {
		if accounts[env] = decl.Accounts[env].Address; accounts[env] == "" {
			return nil, "", xerrors.Wrapf(ErrInput, "%s: organization_baseline.accounts に %s がありません", PlanDeclFile, env)
		}
	}

	return accounts, decl.Policies[denyPolicy], nil
}

// priorID は、addr の変更の前の ID を返す。これから作る resource なら空。what は誤りに出す名前。
func (p attachmentPlan) priorID(addr, what string) (string, error) {
	for _, rc := range p.ResourceChanges {
		if rc.Address != addr || rc.Mode != "managed" || rc.Deposed != "" {
			continue
		}
		if rc.Change.Before != nil && rc.Change.Before.ID != "" {
			return rc.Change.Before.ID, nil
		}
		if slices.Equal(rc.Change.Actions, []string{"create"}) {
			return "", nil
		}

		return "", xerrors.Wrapf(ErrInput, "plan の JSON の %s に、変更の前の ID がありません", what)
	}

	return "", xerrors.Wrapf(ErrInput, "plan の JSON に %s の行がありません", what)
}

// attached は、変更の前に policyID を accountID に付けている行ごとに、plan の後も同じ付けのままかを返す。
func (p attachmentPlan) attached(policyID, accountID string) []bool {
	if policyID == "" || accountID == "" {
		return nil
	}
	var kept []bool
	for _, rc := range p.ResourceChanges {
		b := rc.Change.Before
		if rc.Mode != "managed" || rc.Type != attachmentType || b == nil || b.PolicyID != policyID || b.TargetID != accountID {
			continue
		}
		a := rc.Change.After
		removed := slices.Contains(rc.Change.Actions, "delete") || slices.Contains(rc.Change.Actions, "forget")
		kept = append(kept, !removed && a != nil && a.PolicyID == policyID && a.TargetID == accountID)
	}

	return kept
}
