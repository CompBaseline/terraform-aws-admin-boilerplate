package main

import (
	"regexp"
	"strings"

	"scripts/lib/yamlnode"
)

var cancelStatus = regexp.MustCompile(`(?i)^(always|cancelled|failure|success)\s*\(\s*\)$`)

type cancelValue struct {
	canTrue, canFalse, hasStatus bool
}

func reachesCancelled(expr string) bool {
	v := cancelValueOf(yamlnode.UnwrapExpr(expr))
	return v.hasStatus && v.canTrue
}

// cancelValueOf は打ち切り時の状態関数だけを評価する。PR 種別や準備の成否は両方の結果を許す。
func cancelValueOf(expr string) cancelValue {
	expr = strings.TrimSpace(expr)
	at, wrapped := cancelSplit(expr)
	switch {
	case at >= 0:
		left, right := cancelValueOf(expr[:at]), cancelValueOf(expr[at+2:])
		return combineCancel(expr[at], left, right)
	case wrapped:
		return cancelValueOf(expr[1 : len(expr)-1])
	case strings.HasPrefix(expr, "!"):
		v := cancelValueOf(expr[1:])
		v.canTrue, v.canFalse = v.canFalse, v.canTrue
		return v
	}
	if m := cancelStatus.FindStringSubmatch(expr); m != nil {
		yes := strings.EqualFold(m[1], "always") || strings.EqualFold(m[1], "cancelled")
		return cancelValue{yes, !yes, yes}
	}
	switch strings.ToLower(expr) {
	case "true":
		return cancelValue{canTrue: true}
	case "", "false", "null":
		return cancelValue{canFalse: true}
	default:
		return cancelValue{canTrue: true, canFalse: true}
	}
}

func combineCancel(op byte, left, right cancelValue) cancelValue {
	status := left.hasStatus || right.hasStatus
	switch op {
	case '|':
		return cancelValue{left.canTrue || right.canTrue, left.canFalse && right.canFalse, status}
	case '=', '!':
		same := left.canTrue && right.canTrue || left.canFalse && right.canFalse
		different := left.canTrue && right.canFalse || left.canFalse && right.canTrue
		if op == '!' {
			same, different = different, same
		}
		return cancelValue{same, different, status}
	default:
		return cancelValue{left.canTrue && right.canTrue, left.canFalse || right.canFalse, status}
	}
}

// cancelSplit は、引用・関数の引数・添字の外にある、優先度が最も低い論理演算子を探す。
func cancelSplit(expr string) (at int, wrapped bool) {
	at = -1
	depth, closeAt, comparison := 0, -1, -1
	quoted := false
	for i := 0; i < len(expr); i++ {
		switch {
		case expr[i] == '\'':
			quoted = !quoted
		case quoted:
		case expr[i] == '(' || expr[i] == '[':
			depth++
		case expr[i] == ')' || expr[i] == ']':
			depth--
			if depth == 0 && closeAt < 0 {
				closeAt = i
			}
		case depth == 0 && strings.HasPrefix(expr[i:], "||"):
			return i, false
		case depth == 0 && at < 0 && strings.HasPrefix(expr[i:], "&&"):
			at = i
		case depth == 0 && comparison < 0 && (strings.HasPrefix(expr[i:], "==") || strings.HasPrefix(expr[i:], "!=")):
			comparison = i
		}
	}
	if at < 0 {
		at = comparison
	}
	return at, strings.HasPrefix(expr, "(") && closeAt == len(expr)-1
}
