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
// 拒む SCP が既に付いていて、plan の後も付いたままであることを確かめる。閉じ終えたメンバーは、identity root を持ち、管理
// アカウントの identity root に一時の module も removed block も残らない env。作成の予定は、付いているとは数えない ——
// 閉じる変更の apply が途中で止まったまま、片付けと次の env へ進めてしまう。返す文と誤りは env と件数だけを持つ。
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
	held, err := readAttachments(fsys, plan, closed)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, env := range closed {
		if a := held[env]; len(a) != 1 || !a[0] {
			missing = append(missing, env)
		}
	}
	lines := []string{"立ち上げを閉じたメンバー " + strconv.Itoa(len(closed)) + " 件のうち、" + denyPolicy + " が付いていないもの " + strconv.Itoa(len(missing)) +
		" 件（identity root を持つメンバー " + strconv.Itoa(len(envs)) + " 件、立ち上げの途中 " + strconv.Itoa(len(open)) + " 件）"}
	if len(missing) > 0 {
		return lines, xerrors.Wrapf(ErrDenied, "%s。立ち上げを閉じた変更の、管理アカウントの identity root の apply を先に終えてください", strings.Join(missing, "・"))
	}

	return lines, nil
}

// CheckDeniedDelete は、管理アカウントの identity root の plan（JSON）が、identity root を持つメンバーから、強い role を拒む
// SCP の付けを外さないことを確かめる。立ち上げの途中のメンバーも見る —— 閉じた env を開き直すと、一時の module が戻って
// 付けが外れる。付けの作成は妨げない。返す文と誤りは env と件数だけを持つ。
func CheckDeniedDelete(fsys fs.FS, plan []byte, d Decl) ([]string, error) {
	envs, err := memberEnvs(fsys, d.ManagementEnv)
	if err != nil {
		return nil, err
	}
	held, err := readAttachments(fsys, plan, envs)
	if err != nil {
		return nil, err
	}
	var detached []string
	for _, env := range envs {
		if slices.Contains(held[env], false) {
			detached = append(detached, env)
		}
	}
	lines := []string{denyPolicy + " の付けを外すメンバー " + strconv.Itoa(len(detached)) + " 件（identity root を持つメンバー " + strconv.Itoa(len(envs)) + " 件）"}
	if len(detached) > 0 {
		return lines, xerrors.Wrapf(ErrDenied, "plan が %s の付けを外します。付けの key の名前を変えるだけなら moved block で移してください", strings.Join(detached, "・"))
	}

	return lines, nil
}

type idValues struct {
	ID       string `json:"id"`
	PolicyID string `json:"policy_id"`
	TargetID string `json:"target_id"`
}

type attachmentPlan struct {
	ResourceChanges []struct {
		Address string `json:"address"`
		Mode    string `json:"mode"`
		Type    string `json:"type"`
		// Deposed は、create_before_destroy の置き換えで残った古い実体の印。同じ address の行が2つになる。
		Deposed string `json:"deposed"`
		Change  struct {
			Actions []string  `json:"actions"`
			Before  *idValues `json:"before"`
			After   *idValues `json:"after"`
		} `json:"change"`
	} `json:"resource_changes"`
}

// readAttachments は、envs のアカウントに plan の前から付いている denyPolicy の付けごとに、plan の後も同じアカウントに付いた
// ままかを返す。付けは address でなく、変更の前の2つの ID で探す —— address の key の名前が変わっても見失わない。
func readAttachments(fsys fs.FS, plan []byte, envs []string) (map[string][]bool, error) {
	held := map[string][]bool{}
	if len(envs) == 0 {
		return held, nil
	}
	accounts, policy, err := readAddresses(fsys, envs)
	if err != nil {
		return nil, err
	}
	var p attachmentPlan
	if err := json.Unmarshal(plan, &p); err != nil || p.ResourceChanges == nil {
		return nil, xerrors.Wrapf(ErrInput, "plan の JSON の resource_changes を読めません")
	}
	policyID, err := p.priorID(policy, denyPolicy)
	if err != nil {
		return nil, err
	}
	for _, env := range envs {
		accountID, err := p.priorID(accounts[env], env+" のアカウント")
		if err != nil {
			return nil, err
		}
		held[env] = p.attached(policyID, accountID)
	}

	return held, nil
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
