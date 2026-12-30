package bootstrapclose

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

const (
	policyAddr = `module.org.aws_organizations_policy.this["deny-bootstrap-role"]`
	policyID   = "p-secretdeny"
	planDecl   = `{"policy_plan": {"organization_baseline": {
		"accounts": {"dev": {"address": "module.org.aws_organizations_account.this[\"dev\"]"}, "stg": {"address": "module.org.aws_organizations_account.this[\"stg\"]"}},
		"policies": {"deny-bootstrap-role": "module.org.aws_organizations_policy.this[\"deny-bootstrap-role\"]"}}}}`
)

func accountAddr(env string) string {
	return `module.org.aws_organizations_account.this["` + env + `"]`
}

func accountID(env string) string { return "acct-secret-" + env }

// change は、plan の resource_changes の1行。before か after が nil なら null。
func change(typ, addr string, actions []string, before, after map[string]string) map[string]any {
	return map[string]any{"address": addr, "mode": "managed", "type": typ, "change": map[string]any{"actions": actions, "before": before, "after": after}}
}

func attachment(actions []string, before, after map[string]string) map[string]any {
	return change("aws_organizations_policy_attachment", "module.org.aws_organizations_policy_attachment.this[\"k\"]", actions, before, after)
}

// renamed は、moved block で key を変えた付けの行。
func renamed(row map[string]any) map[string]any {
	row["previous_address"] = row["address"]
	row["address"] = "module.org.aws_organizations_policy_attachment.this[\"renamed\"]"

	return row
}

func ids(policy, target string) map[string]string {
	return map[string]string{"id": target + ":" + policy, "policy_id": policy, "target_id": target}
}

func attachedTo(env string, actions ...string) map[string]any {
	return attachment(actions, ids(policyID, accountID(env)), ids(policyID, accountID(env)))
}

func existing(typ, addr, id string) map[string]any {
	return change(typ, addr, []string{"no-op"}, map[string]string{"id": id}, map[string]string{"id": id})
}

// orgRows は、SCP と、dev と stg のアカウントの行。
func orgRows() []map[string]any {
	return []map[string]any{
		existing("aws_organizations_policy", policyAddr, policyID),
		existing("aws_organizations_account", accountAddr("dev"), accountID("dev")),
		existing("aws_organizations_account", accountAddr("stg"), accountID("stg")),
	}
}

func planOf(t *testing.T, rows ...map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"resource_changes": rows})
	require.NoError(t, err)

	return raw
}

// orgPlan は、orgRows に rows を足した plan。
func orgPlan(t *testing.T, rows ...map[string]any) []byte {
	t.Helper()

	return planOf(t, append(orgRows(), rows...)...)
}

func deniedDecl() Decl {
	return Decl{ManagementEnv: "admin", Usecases: []string{"deployment-identity", "state-backend"}}
}

// deniedRepo は、envs の identity root と、本文が admin の管理アカウントの identity root を持つ木。
func deniedRepo(admin string, envs ...string) fstest.MapFS {
	repo := fstest.MapFS{
		PlanDeclFile:                 {Data: []byte(planDecl)},
		"env/admin/identity/main.tf": {Data: []byte(admin)},
	}
	for _, e := range envs {
		repo["env/"+e+"/identity/main.tf"] = &fstest.MapFile{Data: []byte("module \"state_backend\" {}\n")}
	}

	return repo
}

const (
	tempStg    = "module \"state_backend_stg\" {}\nmodule \"deployment_identity_stg\" {}\n"
	removedStg = "removed {\n  from = module.state_backend_stg\n  lifecycle {\n    destroy = false\n  }\n}\n"
)

// noSecret は、文と誤りに plan の ID が入らないことを確かめる。
func noSecret(t *testing.T, lines []string, err error) {
	t.Helper()
	text := strings.Join(lines, "\n")
	if err != nil {
		text += err.Error()
	}
	assert.NotContains(t, text, "secret")
}

func TestCheckDenied(t *testing.T) {
	t.Parallel()
	const none = ""

	for name, c := range map[string]struct {
		admin string
		envs  []string
		rows  []map[string]any
		want  string
	}{
		"変わらない付け":                    {none, []string{"dev", "stg"}, []map[string]any{attachedTo("dev", "no-op"), attachedTo("stg", "no-op")}, "立ち上げを閉じたメンバー 2 件のうち、deny-bootstrap-role が付いていないもの 0 件（identity root を持つメンバー 2 件、立ち上げの途中 0 件）"},
		"付け先の変わらない更新":                {none, []string{"dev"}, []map[string]any{attachedTo("dev", "update")}, "立ち上げを閉じたメンバー 1 件のうち、deny-bootstrap-role が付いていないもの 0 件（identity root を持つメンバー 1 件、立ち上げの途中 0 件）"},
		"一時の module が残る env は見ない":    {tempStg, []string{"dev", "stg"}, []map[string]any{attachedTo("dev", "no-op")}, "立ち上げを閉じたメンバー 1 件のうち、deny-bootstrap-role が付いていないもの 0 件（identity root を持つメンバー 2 件、立ち上げの途中 1 件）"},
		"removed block が残る env は見ない": {removedStg, []string{"dev", "stg"}, []map[string]any{attachedTo("dev", "no-op")}, "立ち上げを閉じたメンバー 1 件のうち、deny-bootstrap-role が付いていないもの 0 件（identity root を持つメンバー 2 件、立ち上げの途中 1 件）"},
		"identity root の無い env は見ない": {none, []string{"dev"}, []map[string]any{attachedTo("dev", "no-op")}, "立ち上げを閉じたメンバー 1 件のうち、deny-bootstrap-role が付いていないもの 0 件（identity root を持つメンバー 1 件、立ち上げの途中 0 件）"},
		"root を消した env の付けを外す":       {none, []string{"dev"}, []map[string]any{attachedTo("dev", "no-op"), attachment([]string{"delete"}, ids(policyID, accountID("stg")), nil)}, "立ち上げを閉じたメンバー 1 件のうち、deny-bootstrap-role が付いていないもの 0 件（identity root を持つメンバー 1 件、立ち上げの途中 0 件）"},
	} {
		t.Run(name+"は通る", func(t *testing.T) {
			t.Parallel()
			lines, err := CheckDenied(deniedRepo(c.admin, c.envs...), orgPlan(t, c.rows...), deniedDecl())
			require.NoError(t, err)
			assert.Equal(t, []string{c.want}, lines)
		})
	}

	t.Run("閉じたメンバーが無ければ、plan と宣言を読まずに 0 件で通る", func(t *testing.T) {
		t.Parallel()
		repo := deniedRepo("")
		delete(repo, PlanDeclFile)
		lines, err := CheckDenied(repo, []byte("{"), deniedDecl())
		require.NoError(t, err)
		assert.Equal(t, []string{"立ち上げを閉じたメンバー 0 件のうち、deny-bootstrap-role が付いていないもの 0 件（identity root を持つメンバー 0 件、立ち上げの途中 0 件）"}, lines)
	})

	t.Run("SCP の本文の更新と、付けの key の改名は通る", func(t *testing.T) {
		t.Parallel()
		rows := orgRows()
		rows[0] = change("aws_organizations_policy", policyAddr, []string{"update"}, map[string]string{"id": policyID}, map[string]string{"id": policyID})
		_, err := CheckDenied(deniedRepo("", "dev"), planOf(t, append(rows, renamed(attachedTo("dev", "no-op")))...), deniedDecl())
		require.NoError(t, err)
	})

	dev := ids(policyID, accountID("dev"))
	for name, rows := range map[string][]map[string]any{
		"付けが無い":         nil,
		"作成の予定だけ":       {attachment([]string{"create"}, nil, dev)},
		"置き換え":          {attachedTo("dev", "delete", "create")},
		"作ってから消す置き換え":   {attachedTo("dev", "create", "delete")},
		"削除":            {attachment([]string{"delete"}, dev, nil)},
		"forget":        {attachment([]string{"forget"}, dev, nil)},
		"別のアカウントへの付け":   {attachment([]string{"no-op"}, ids(policyID, "acct-secret-other"), ids(policyID, "acct-secret-other"))},
		"別の policy の付け": {attachment([]string{"no-op"}, ids("p-secretother", accountID("dev")), ids("p-secretother", accountID("dev")))},
		"付け先を変える更新":     {attachment([]string{"update"}, dev, ids(policyID, "acct-secret-other"))},
		"policy を変える更新": {attachment([]string{"update"}, dev, ids("p-secretother", accountID("dev")))},
		"付け先が決まらない更新":   {attachment([]string{"update"}, dev, map[string]string{"policy_id": policyID})},
		"付けが2つ":         {attachedTo("dev", "no-op"), attachedTo("dev", "no-op")},
		"別の型の行":         {change("aws_organizations_other", "x.y", []string{"no-op"}, dev, dev)},
	} {
		t.Run(name+"なら、欠けた env だけを挙げて落ちる", func(t *testing.T) {
			t.Parallel()
			lines, err := CheckDenied(deniedRepo("", "dev", "stg"), orgPlan(t, append(rows, attachedTo("stg", "no-op"))...), deniedDecl())
			require.ErrorIs(t, err, ErrDenied)
			assert.ErrorContains(t, err, "dev。")
			assert.NotContains(t, err.Error(), "stg")
			assert.Equal(t, []string{"立ち上げを閉じたメンバー 2 件のうち、deny-bootstrap-role が付いていないもの 1 件（identity root を持つメンバー 2 件、立ち上げの途中 0 件）"}, lines)
			noSecret(t, lines, err)
		})
	}

	t.Run("SCP をこれから作るなら、どのメンバーにも付いていない", func(t *testing.T) {
		t.Parallel()
		rows := orgRows()
		rows[0] = change("aws_organizations_policy", policyAddr, []string{"create"}, nil, map[string]string{})
		_, err := CheckDenied(deniedRepo("", "dev", "stg"), planOf(t, rows...), deniedDecl())
		require.ErrorIs(t, err, ErrDenied)
		assert.ErrorContains(t, err, "dev・stg")
	})

	t.Run("管理アカウントの identity root を読めなければ読めない", func(t *testing.T) {
		t.Parallel()
		_, err := CheckDenied(deniedRepo("removed {\n", "dev"), orgPlan(t, attachedTo("dev", "no-op")), deniedDecl())
		require.ErrorIs(t, err, ErrInput)
	})
}

func TestCheckDeniedDelete(t *testing.T) {
	t.Parallel()
	dev := ids(policyID, accountID("dev"))

	for name, c := range map[string]struct {
		admin string
		rows  []map[string]any
	}{
		"変わらない付け":             {"", []map[string]any{attachedTo("dev", "no-op")}},
		"付けの作成":               {"", []map[string]any{attachment([]string{"create"}, nil, dev)}},
		"付けが無い":               {"", nil},
		"root の無い env の付けの削除": {"", []map[string]any{attachedTo("dev", "no-op"), attachment([]string{"delete"}, ids(policyID, accountID("stg")), nil)}},
		"読めない removed block":  {"removed {\n", []map[string]any{attachedTo("dev", "no-op")}},
	} {
		t.Run(name+"は通る", func(t *testing.T) {
			t.Parallel()
			lines, err := CheckDeniedDelete(deniedRepo(c.admin, "dev"), orgPlan(t, c.rows...), deniedDecl())
			require.NoError(t, err)
			assert.Equal(t, []string{"deny-bootstrap-role の付けを外すメンバー 0 件（identity root を持つメンバー 1 件）"}, lines)
		})
	}

	t.Run("手で消えた SCP を作り直す plan は通る", func(t *testing.T) {
		t.Parallel()
		rows := orgRows()
		rows[0] = change("aws_organizations_policy", policyAddr, []string{"create"}, nil, map[string]string{})
		_, err := CheckDeniedDelete(deniedRepo("", "dev"), planOf(t, append(rows, attachment([]string{"create"}, nil, map[string]string{"target_id": accountID("dev")}))...), deniedDecl())
		require.NoError(t, err)
	})

	for name, c := range map[string]struct {
		admin string
		row   map[string]any
	}{
		"root が在るままの削除":      {"", attachment([]string{"delete"}, dev, nil)},
		"forget":             {"", attachment([]string{"forget"}, dev, nil)},
		"置き換え":               {"", attachedTo("dev", "delete", "create")},
		"付け先を変える更新":          {"", attachment([]string{"update"}, dev, ids(policyID, "acct-secret-other"))},
		"一時の module を戻す開き直し": {"module \"state_backend_dev\" {}\nmodule \"deployment_identity_dev\" {}\n", attachment([]string{"delete"}, dev, nil)},
	} {
		t.Run(name+"は落ちる", func(t *testing.T) {
			t.Parallel()
			lines, err := CheckDeniedDelete(deniedRepo(c.admin, "dev", "stg"), orgPlan(t, c.row, attachedTo("stg", "no-op")), deniedDecl())
			require.ErrorIs(t, err, ErrDenied)
			assert.ErrorContains(t, err, "plan が dev の付けを外します")
			assert.Equal(t, []string{"deny-bootstrap-role の付けを外すメンバー 1 件（identity root を持つメンバー 2 件）"}, lines)
			noSecret(t, lines, err)
		})
	}

	t.Run("付けたままの行の後に外す行が在れば落ちる", func(t *testing.T) {
		t.Parallel()
		_, err := CheckDeniedDelete(deniedRepo("", "dev"), orgPlan(t, attachedTo("dev", "no-op"), attachment([]string{"delete"}, dev, nil)), deniedDecl())
		require.ErrorIs(t, err, ErrDenied)
	})

	t.Run("key の改名と同時に外しても落ちる", func(t *testing.T) {
		t.Parallel()
		_, err := CheckDeniedDelete(deniedRepo("", "dev"), orgPlan(t, renamed(attachment([]string{"delete"}, dev, nil))), deniedDecl())
		require.ErrorIs(t, err, ErrDenied)
	})

	t.Run("SCP とアカウントの ID が変わる plan でも、変更の前の ID で付けを探す", func(t *testing.T) {
		t.Parallel()
		rows := []map[string]any{
			change("aws_organizations_policy", policyAddr, []string{"delete", "create"}, map[string]string{"id": policyID}, map[string]string{"id": "p-secretnew"}),
			change("aws_organizations_account", accountAddr("dev"), []string{"delete", "create"}, map[string]string{"id": accountID("dev")}, map[string]string{"id": "acct-secret-new"}),
			attachment([]string{"delete", "create"}, dev, ids("p-secretnew", "acct-secret-new")),
		}
		_, err := CheckDeniedDelete(deniedRepo("", "dev"), planOf(t, rows...), deniedDecl())
		require.ErrorIs(t, err, ErrDenied)
	})

	t.Run("plan を読めなければ読めない", func(t *testing.T) {
		t.Parallel()
		_, err := CheckDeniedDelete(deniedRepo("", "dev"), []byte("{"), deniedDecl())
		require.ErrorIs(t, err, ErrInput)
	})
}

func Test_readAttachments(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		plan func(t *testing.T) []byte
		want string
	}{
		"plan が JSON でない":      {func(*testing.T) []byte { return []byte("{") }, "resource_changes"},
		"resource_changes が無い": {func(*testing.T) []byte { return []byte("{}") }, "resource_changes"},
		"SCP の行が無い":            {func(t *testing.T) []byte { t.Helper(); return planOf(t, orgRows()[1:]...) }, "deny-bootstrap-role の行がありません"},
		"アカウントの行が無い":           {func(t *testing.T) []byte { t.Helper(); return planOf(t, orgRows()[:1]...) }, "dev のアカウント の行がありません"},
		"アカウントの変更の前の ID が無い": {func(t *testing.T) []byte {
			t.Helper()
			return planOf(t, orgRows()[0], change("aws_organizations_account", accountAddr("dev"), []string{"no-op"}, map[string]string{}, nil))
		}, "dev のアカウント に、変更の前の ID がありません"},
	} {
		t.Run(name+"なら読めない", func(t *testing.T) {
			t.Parallel()
			_, err := readAttachments(deniedRepo(""), c.plan(t), []string{"dev"})
			require.ErrorIs(t, err, ErrInput)
			assert.ErrorContains(t, err, c.want)
		})
	}

	t.Run("宣言を読めなければ読めない", func(t *testing.T) {
		t.Parallel()
		_, err := readAttachments(fstest.MapFS{}, orgPlan(t), []string{"dev"})
		require.ErrorIs(t, err, ErrInput)
	})
}

func Test_readAddresses(t *testing.T) {
	t.Parallel()

	for name, src := range map[string]string{
		"JSON でない":      "{",
		"SCP が無い":       strings.Replace(planDecl, `"deny-bootstrap-role":`, `"other":`, 1),
		"env のアカウントが無い": strings.Replace(planDecl, `"dev": {`, `"other": {`, 1),
	} {
		t.Run(name+"なら読めない", func(t *testing.T) {
			t.Parallel()
			_, _, err := readAddresses(fstest.MapFS{PlanDeclFile: {Data: []byte(src)}}, []string{"dev"})
			require.ErrorIs(t, err, ErrInput)
		})
	}

	t.Run("env ごとのアカウントと SCP の address を返す", func(t *testing.T) {
		t.Parallel()
		accounts, policy, err := readAddresses(fstest.MapFS{PlanDeclFile: {Data: []byte(planDecl)}}, []string{"stg"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"stg": accountAddr("stg")}, accounts)
		assert.Equal(t, policyAddr, policy)
	})

	t.Run("このリポジトリの宣言から、メンバー全部のアカウントと SCP を読める", func(t *testing.T) {
		t.Parallel()
		accounts, policy, err := readAddresses(os.DirFS("../../.."), pendingenvs.Members())
		require.NoError(t, err)
		for _, env := range pendingenvs.Members() {
			assert.Contains(t, accounts[env], `aws_organizations_account.this["`+env+`"]`)
		}
		assert.Contains(t, policy, "aws_organizations_policy.")
	})
}

func Test_attachmentPlan_priorID(t *testing.T) {
	t.Parallel()
	var p attachmentPlan
	old := existing("aws_organizations_policy", policyAddr, "p-secretold")
	old["deposed"] = "0a1b2c3d"
	require.NoError(t, json.Unmarshal(planOf(t, append([]map[string]any{old}, orgRows()...)...), &p))
	got, err := p.priorID(policyAddr, "x")
	require.NoError(t, err)
	assert.Equal(t, policyID, got, "置き換えで残った古い実体の ID は使わない")
}

func Test_attachmentPlan_attached(t *testing.T) {
	t.Parallel()
	var p attachmentPlan
	require.NoError(t, json.Unmarshal(orgPlan(t, attachedTo("dev", "no-op"), attachment([]string{"delete"}, ids(policyID, accountID("dev")), nil)), &p))
	assert.Equal(t, []bool{true, false}, p.attached(policyID, accountID("dev")))
	assert.Empty(t, p.attached("", accountID("dev")))
	assert.Empty(t, p.attached(policyID, ""))
}
