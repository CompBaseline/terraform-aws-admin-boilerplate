package main

import (
	"bufio"
	"fmt"
	"io"

	"scripts/lib/closedloop"
	"scripts/lib/xerrors"
)

var errFindingApproval = xerrors.New("公開用の所見は利用者が端末で確認して承認してください")

func approveFinding(st closedloop.Store, id string, interactive bool, in io.Reader, out io.Writer) error {
	if !interactive {
		return errFindingApproval
	}
	note, err := st.Finding(id)
	if err != nil {
		return err
	}
	cfg, err := closedloop.LoadConfig(st.Repo)
	if err != nil {
		return err
	}
	labels := make([]string, 0, len(cfg.Rules))
	for _, rule := range cfg.Rules {
		labels = append(labels, rule.Label)
	}
	category, body := workerFinding(note, labels)
	if body == "" {
		return errFindingApproval
	}
	fmt.Fprintf(out, "公開対象の所見（窓 %s）\n分類: %s\n%s\n上の所見を公開してよければ窓 ID を入力してください。\n", id, category, body)
	reply := bufio.NewScanner(in)
	if !reply.Scan() || reply.Text() != id {
		return errFindingApproval
	}
	return st.ApproveFinding(id, note)
}
