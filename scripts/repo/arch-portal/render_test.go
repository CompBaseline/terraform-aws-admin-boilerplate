package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_renderGraph(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("枠・線・空の subnet を graph に、名前と属性を注釈に書く", func(t *testing.T) {
			t.Parallel()
			subnet := []resource{{Type: subnetType}}
			graph, notes, err := renderGraph(drawing{
				usecase: usecase{Name: "net"},
				nodes: []node{
					{id: "aws_vpc.main", attrs: map[string]string{"cidr_block": "10.0.0.0/16"}},
					{id: "aws_subnet.a", in: []string{"aws_vpc.main", "tv_aws_az.az1"}, from: subnet},
					{id: "aws_subnet.b", in: []string{"aws_vpc.main", "tv_aws_az.az1"}, from: subnet},
					{id: "aws_nat_gateway.n", label: "NAT", in: []string{"aws_subnet.b"}},
					{id: "aws_sns_topic.ops", label: "Topic"},
				},
				edges: []edge{{"aws_nat_gateway.n", "aws_sns_topic.ops", "Sends"}, {"aws_vpc.main", "aws_sns_topic.ops", ""}},
			})
			require.NoError(t, err)

			var g map[string][]string
			require.NoError(t, json.Unmarshal([]byte(graph), &g))
			assert.Equal(t, map[string][]string{
				"aws_vpc.main":      {"tv_aws_az.az1", "aws_sns_topic.ops"},
				"tv_aws_az.az1":     {"aws_subnet.a", "aws_subnet.b"},
				"aws_subnet.a":      {"tv_blank.empty~1"},
				"aws_subnet.b":      {"aws_nat_gateway.n"},
				"aws_nat_gateway.n": {"aws_sns_topic.ops"},
				"aws_sns_topic.ops": {},
			}, g)

			var a annotation
			require.NoError(t, json.Unmarshal([]byte(notes), &a))
			assert.Equal(t, annotation{
				Format: "0.3", Title: "net",
				Connect: map[string][]map[string]string{"aws_nat_gateway.n": {{"aws_sns_topic.ops": "Sends"}}},
				Update: map[string]map[string]string{
					"aws_vpc.main": {"cidr_block": "10.0.0.0/16"}, "aws_nat_gateway.n": {"label": "NAT"}, "aws_sns_topic.ops": {"label": "Topic"},
				},
			}, a)
		})
		t.Run("同じ部品から出る線の名前を、どちらも残す", func(t *testing.T) {
			t.Parallel()
			_, notes, err := renderGraph(drawing{edges: []edge{{"a.a", "b.b", "Reads"}, {"a.a", "c.c", "Writes"}}})
			require.NoError(t, err)
			var a annotation
			require.NoError(t, json.Unmarshal([]byte(notes), &a))
			assert.Equal(t, map[string][]map[string]string{"a.a": {{"b.b": "Reads"}, {"c.c": "Writes"}}}, a.Connect)
		})
	})
}

func Test_jsonText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("字下げし、改行で終える", func(t *testing.T) {
			t.Parallel()
			got, err := jsonText(map[string]int{"a": 1})
			require.NoError(t, err)
			assert.Equal(t, "{\n  \"a\": 1\n}\n", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("JSON にできない値なら落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := jsonText(make(chan int))
			var want *json.UnsupportedTypeError
			require.ErrorAs(t, err, &want)
		})
	})
}

func Test_fillSubnets(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("中に部品の無い subnet だけへ、番号の違う空の部品を入れる", func(t *testing.T) {
			t.Parallel()
			subnet := []resource{{Type: subnetType}}
			g := map[string][]string{"s.a": {}, "s.full": {"n.n"}, "s.b": {}, "v.v": {}, "o.o": {}}
			fillSubnets(g, []node{
				{id: "s.a", from: subnet}, {id: "s.full", from: subnet}, {id: "s.b", from: subnet},
				{id: "v.v", from: []resource{{Type: "aws_vpc"}}}, {id: "o.o"},
			})
			assert.Equal(t, map[string][]string{
				"s.a": {"tv_blank.empty~1"}, "s.full": {"n.n"}, "s.b": {"tv_blank.empty~2"}, "v.v": {}, "o.o": {},
			}, g)
		})
	})
}

func Test_pageOf(t *testing.T) {
	t.Parallel()

	t.Run("部品は名前か id で、線は両端と意味で、文字にする", func(t *testing.T) {
		t.Parallel()
		got := pageOf(usecase{Name: "n", Form: formDiagram}, drawing{
			nodes:   []node{{id: "aws_vpc.main"}, {id: "aws_iam_role.w", label: "Role"}},
			edges:   []edge{{from: "aws_iam_role.w", to: "aws_vpc.main", label: "Uses"}, {from: "aws_vpc.main", to: "aws_iam_role.w"}},
			omitted: []string{"aws_a"},
		})
		assert.Equal(t, page{
			Name: "n", Form: formDiagram, Lines: 2, Omitted: []string{"aws_a"},
			Parts: []string{"main", "Role"}, Links: []string{"Role → main（Uses）", "main → Role"},
		}, got)
	})
}
