package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_cancelValueOf(t *testing.T) {
	t.Parallel()
	assert.Equal(t, cancelValue{canTrue: true, hasStatus: true}, cancelValueOf("cancelled() || failure()"))
	assert.Equal(t, cancelValue{canFalse: true, hasStatus: true}, cancelValueOf("always() && !cancelled()"))
	assert.Equal(t, cancelValue{canTrue: true, canFalse: true, hasStatus: true}, cancelValueOf("always() && inputs.ready"))
	assert.Equal(t, cancelValue{canFalse: true}, cancelValueOf("null"))
}

func Test_combineCancel(t *testing.T) {
	t.Parallel()
	cancelled := cancelValue{canTrue: true, hasStatus: true}
	no := cancelValue{canFalse: true}
	assert.Equal(t, cancelled, combineCancel('|', cancelled, no))
	assert.Equal(t, cancelled, combineCancel('!', cancelled, no))
	assert.Equal(t, cancelValue{canFalse: true, hasStatus: true}, combineCancel('=', cancelled, no))
	assert.Equal(t, cancelValue{canFalse: true, hasStatus: true}, combineCancel('&', cancelled, no))
}

func Test_cancelSplit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		expr    string
		at      int
		wrapped bool
	}{
		{"a && b || c", 7, false},
		{"(a && b)", -1, true},
		{"contains(list, 'a || b') && c", 25, false},
		{"items[1] == true", 9, false},
	} {
		at, wrapped := cancelSplit(tc.expr)
		assert.Equal(t, tc.at, at, tc.expr)
		assert.Equal(t, tc.wrapped, wrapped, tc.expr)
	}
}
