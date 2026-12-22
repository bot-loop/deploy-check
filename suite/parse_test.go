package suite

import (
	"reflect"
	"strings"
	"testing"
)

func parseOK(t *testing.T, src string) []Entry {
	t.Helper()
	f, violations := ParseFile("a.hurl", []byte(src))
	if len(violations) != 0 {
		t.Fatalf("violations = %v", violations)
	}
	return f.Entries
}

func TestParseEntries(t *testing.T) {
	src := "# c\r\nGET {{base_url}}/a\r\nAccept: */*\r\n[Options]\r\ndelay: 1\r\nHTTP 200\r\nX-Demo: 1\r\n" +
		"[Captures]\r\nid: jsonpath \"$.id\"\r\n[Asserts]\r\nstatus < 300\r\nheader \"X\" exists\r\n\r\n" +
		"DELETE {{base_url}}/b\r\nHTTP/2 404\r\n{\"e\":1}\r\n"
	want := []Entry{
		{
			Line: 2, Method: "GET", URL: "{{base_url}}/a", Status: "200",
			Options: []Line{{5, "delay: 1"}},
			Asserts: []Line{{7, "X-Demo: 1"}, {11, "status < 300"}, {12, `header "X" exists`}},
		},
		{Line: 14, Method: "DELETE", URL: "{{base_url}}/b", Status: "404", Asserts: []Line{{16, `{"e":1}`}}},
	}
	if got := parseOK(t, src); !reflect.DeepEqual(got, want) {
		t.Fatalf("entries = %+v", got)
	}
}

func TestParseJSONBodyEnds(t *testing.T) {
	src := "POST {{base_url}}/a\n{\n  \"a\": [\n    {\"b\": \"}\"}\n  ]\n}\nHTTP 201\n[\n1,\n2\n]\nGET {{base_url}}/b\nHTTP 200\n{}\n"
	got := parseOK(t, src)
	if len(got) != 2 || len(got[0].Asserts) != 1 || got[0].Asserts[0] != (Line{8, "[\n1,\n2\n]"}) || got[1].Line != 12 {
		t.Fatalf("entries = %+v", got)
	}
}

func TestParseStripsComments(t *testing.T) {
	src := "GET {{base_url}}/a\nHTTP 200\n" +
		"X-A: v # c\n" +
		"X-B: a\\#b # c\n" +
		"X-C: \"v # c\n" +
		"[Asserts]\n" +
		"jsonpath \"$.a\" == \"#\\\"#\" # c\n" +
		"body matches /a\\/#b/ # c\n" +
		"body contains `#` # c\n"
	var got []string
	for _, a := range parseOK(t, src)[0].Asserts {
		got = append(got, a.Text)
	}
	want := []string{"X-A: v", `X-B: a\#b`, `X-C: "v`, `jsonpath "$.a" == "#\"#"`, `body matches /a\/#b/`, "body contains `#`"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("asserts = %q", got)
	}
}

func TestParseRejectsUnknownSyntax(t *testing.T) {
	const request = "GET {{base_url}}/a\n"
	const response = request + "HTTP 200\n"
	for name, src := range map[string]string{
		"text before request":        "hello\n",
		"section before request":     "[Asserts]\n",
		"response without request":   "HTTP 200\n",
		"second response":            response + "HTTP 200\n",
		"bad status":                 request + "HTTP 600\n",
		"unknown section":            request + "[BasicAuth]\n",
		"response section early":     request + "[Asserts]\n",
		"request section late":       response + "[Options]\n",
		"xml body":                   request + "<a/>\n",
		"multiline body":             request + "```\nx\n```\n",
		"oneline body":               request + "`x`\n",
		"file body":                  request + "file,a.bin;\n",
		"base64 body":                request + "base64,aGk=;\n",
		"hex body":                   request + "hex,00;\n",
		"header after body":          request + "{}\nAccept: */*\n",
		"section after body":         response + "{}\n[Asserts]\n",
		"unterminated json":          request + "{\n\"a\": 1\n",
		"json with comment":          request + "{} # c\n",
		"invalid json":               request + "{a}\n",
		"spaced option":              request + "[Options]\nskip : true\n",
		"option without name":        request + "[Options]\ntrue\n",
		"request among asserts":      response + "[Asserts]\nGET   http://other.invalid/\n",
		"multiline string in assert": response + "[Asserts]\nbody == ```\n",
		"trailing request comment":   "GET {{base_url}}/a # c\n",
		"control character":          "GET {{base_url}}/a\rskip\n",
		"invalid utf-8":              "\xff\n",
		// 주석 줄은 문법 규칙이 읽지 않아 인코딩과 제어 문자 검사만 거부할 수 있다.
		"invalid utf-8 in comment":     "# \xff\nGET {{base_url}}/a\n",
		"control character in comment": "# a\x01b\nGET {{base_url}}/a\n",
		"too large":                    "#" + strings.Repeat("a", maxFile),
	} {
		t.Run(name, func(t *testing.T) {
			_, violations := ParseFile("a.hurl", []byte(src))
			if len(violations) == 0 || violations[0].Rule != "syntax" || violations[0].File != "a.hurl" {
				t.Fatalf("violations = %v", violations)
			}
		})
	}
}

func TestParseRejectsBaseURLCapture(t *testing.T) {
	_, violations := ParseFile("a.hurl", []byte("GET {{base_url}}/a\nHTTP 200\n[Captures]\nbase_url: header \"Location\"\n"))
	wantRules(t, violations, "target")
}
