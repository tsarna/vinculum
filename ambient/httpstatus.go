package ambient

import (
	"github.com/tsarna/ctyx/httpstatuscty"
	cfg "github.com/tsarna/vinculum/config"
	"github.com/zclconf/go-cty/cty"
)

func init() {
	cfg.RegisterAmbientProvider("http_status", func(_ *cfg.Config) cty.Value {
		return httpstatuscty.Object()
	}, cfg.WithNamespaceSchema(httpStatusNamespace))
}

// httpStatusNamespace describes `http_status`. Every member says the same thing
// — it is a status code — and differs only in which one, so the summary is
// uniform and the code itself is the emitted value.
var httpStatusNamespace = cfg.NamespaceSchema{
	Summary: "Constants for the HTTP status codes.",
	Doc: "Names are PascalCase, matching Go's `net/http` package: `http_status.OK` is `200`, " +
		"`http_status.NotFound` is `404`. All standard 1xx–5xx codes are included — run " +
		"`vinculum man http_status` for the list. Prefer these to bare integers: " +
		"`status = http_status.NoContent` says what `status = 204` means.\n\n" +
		"One member is not a status code. `http_status.bycode` goes the other way, mapping a " +
		"code you were given back to its name: `http_status.bycode[\"404\"]` is `\"NotFound\"`.",
	DocPage:              "config.md#variables",
	Constant:             true,
	UniformMemberSummary: "The numeric HTTP status code.",
	Members: map[string]cfg.MemberMeta{
		"bycode": {
			Summary: "Status code to name, keyed by the code as a string.",
			Doc: "For turning a code you were given back into something readable: " +
				"`http_status.bycode[\"404\"]` is `\"NotFound\"`. HCL coerces an integer key to a " +
				"string, so `http_status.bycode[404]` works too.",
		},
	},
}
