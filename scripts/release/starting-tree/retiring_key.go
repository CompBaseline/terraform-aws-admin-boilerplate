package main

import (
	"fmt"
	"io"
	"strings"

	"scripts/lib/xerrors"
)

const (
	retiringKeyID  = "retiring_output_key_id"
	retiringKeyARN = "retiring_output_key_arn"
	// retiringKeyExpr は、完成の木のメンバーの root が鍵の ARN を組む式。
	retiringKeyExpr = `"${split("key/", module.state_backend.state_key_arn)[0]}key/${local.retiring_output_key_id}"`
)

// retiringKeyLocals は、一時の deployment-identity に渡す、退役の途中の旧の出力の鍵の ARN を作ります。
func retiringKeyLocals(complete rootSource, env string) (string, error) {
	arn, err := complete.local(retiringKeyARN)
	if err != nil {
		return "", err
	}

	if got := complete.text(arn); got != retiringKeyExpr {
		return "", xerrors.Wrapf(errShape, "完成の木の local.%s の式が違います: %s", retiringKeyARN, got)
	}

	id, err := complete.local(retiringKeyID)
	if err != nil {
		return "", err
	}

	key, err := complete.constant(id)
	if err != nil {
		return "", err
	}

	expr := strings.NewReplacer("module.state_backend.", "module.state_backend_"+identifier(env)+".", "local."+retiringKeyID, "local.member_"+retiringKeyID).Replace(retiringKeyExpr)

	return fmt.Sprintf(`locals {
# この鍵は、このリポジトリの組織にだけ在る。サンプルを外していない木から作った変更は、新しい組織へ apply しない。
member_%s = %s
member_%s = %s
}
`, retiringKeyID, key, retiringKeyARN, expr), nil
}

// warnRetiringKey は、旧の鍵を持つ木から作る段2 の変更を、新しい組織へ当てられないことを出します。
func warnRetiringKey(w io.Writer) {
	_, _ = fmt.Fprintln(w, "⚠️ この木から作る段2 の変更は、新しい組織に当てられません。退役中の鍵の ARN（output_key_arn）が、このリポジトリの組織の鍵を指すためです。サンプルを外した木から始めてください")
}
