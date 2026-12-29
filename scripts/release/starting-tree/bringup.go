package main

import (
	"fmt"
	"io"

	"github.com/zclconf/go-cty/cty"

	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

// executorKey は、段4 の実行者の名前を持つ、root の local と Policy の宣言の両方の鍵です。
const executorKey = "bootstrap_executor_user_name"

const executorValue = `"bootstrap-executor"`

// runBringUp は、bootstrap の段4 の間だけの値（Identity Center の無効と、実行者の名前）を、root と Policy の宣言に入れます。
// 開始の木でなければ errState、index に載っていない変更が在れば errDirty です。index には載せないので、
// git restore --worktree で元に戻せます。
func runBringUp(root string, git gitFunc, w io.Writer) error {
	created, err := classify(root)
	if err != nil {
		return err
	}

	if !created {
		return xerrors.Wrap(errState, "段4 の値を入れられるのは、管理アカウントだけの木です")
	}

	if err := settled(git, pendingenvs.Members()); err != nil {
		return err
	}

	t, err := trackedTree(root, git)
	if err != nil {
		return err
	}

	if err := t.edit(adminIdentity, bringUpLocals); err != nil {
		return err
	}

	if err := t.edit(policyDeclFile, declareExecutor); err != nil {
		return err
	}

	t.report(w)

	if err := t.write(); err != nil {
		return xerrors.Join(errWrite, err, xerrors.Newf("元に戻す: %s", restore))
	}

	_, _ = fmt.Fprintf(w, "✅ bootstrap の段4 の間の値を入れました。元に戻す: %s\n", restore)

	return nil
}

func bringUpLocals(src string) (string, error) {
	out, err := setLocal(src, "identity_center_enabled", cty.True, "false")
	if err != nil {
		return "", err
	}

	return setLocal(out, executorKey, cty.NullVal(cty.DynamicPseudoType), executorValue)
}

func declareExecutor(src string) (string, error) {
	kids, _, err := children(src, "policy_plan")
	if err != nil {
		return "", err
	}

	for _, k := range kids {
		if k.key != executorKey {
			continue
		}

		if got := src[k.value:k.end]; got != "null" {
			return "", xerrors.Wrapf(errShape, "policy_plan.%s が null ではなく %s です", executorKey, got)
		}

		out, err := replaceValue(src, executorValue, "policy_plan", executorKey)
		if err != nil {
			return "", err
		}

		return valid(out)
	}

	return "", xerrors.Wrapf(errShape, "policy_plan.%s がありません", executorKey)
}
