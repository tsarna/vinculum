package ambient_test

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tsarna/ctyx/httpstatuscty"
	"github.com/zclconf/go-cty/cty"
)

func TestHTTPStatusInExpressions(t *testing.T) {
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{
		"http_status": httpstatuscty.Object(),
	}}
	eval := func(src string) (cty.Value, hcl.Diagnostics) {
		expr, diags := hclsyntax.ParseExpression([]byte(src), "test", hcl.InitialPos)
		require.False(t, diags.HasErrors(), diags.Error())
		return expr.Value(ctx)
	}

	for src, want := range map[string]cty.Value{
		`http_status.NotFound`:      cty.NumberIntVal(404),
		`http_status.bycode["404"]`: cty.StringVal("NotFound"),
		`http_status.bycode[404]`:   cty.StringVal("NotFound"),
	} {
		v, diags := eval(src)
		require.False(t, diags.HasErrors(), "%s: %s", src, diags.Error())
		assert.True(t, want.RawEquals(v), "%s: got %#v", src, v)
	}

	_, diags := eval(`http_status.NotFund`)
	assert.True(t, diags.HasErrors())
}
