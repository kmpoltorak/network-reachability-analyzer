package importer

import "testing"

func TestImportFormatsAndExplicitProduct(t *testing.T) {
	for _, req := range []Request{
		{Format: "text", Data: "example.com:443\nexample.com:443\n[2001:db8::1]:80"},
		{Format: "csv", Data: "host,port\nexample.com,443\nexample.com,443\n2001:db8::1,80"},
		{Format: "yaml", Data: "endpoints:\n  - {host: example.com, port: 443}\n  - {host: example.com, port: 443}\n  - {host: '2001:db8::1', port: 80}"},
	} {
		preview, err := Parse(req)
		if err != nil || len(preview.Endpoints) != 2 || preview.Duplicates != 1 || len(preview.Errors) != 0 {
			t.Fatalf("%s: %+v, %v", req.Format, preview, err)
		}
	}
	req := Request{Format: "cartesian", Hosts: "example.com example.net", Ports: "80 443"}
	if _, err := Parse(req); err == nil {
		t.Fatal("implicit cartesian product accepted")
	}
	req.Cartesian = true
	if preview, err := Parse(req); err != nil || len(preview.Endpoints) != 4 {
		t.Fatalf("explicit product: %+v, %v", preview, err)
	}
	preview, err := Parse(Request{Format: "text", Data: "example.com:0\nnot a target\nexample.net:443"})
	if err != nil || len(preview.Errors) != 2 || len(preview.Endpoints) != 1 {
		t.Fatalf("validation: %+v, %v", preview, err)
	}
}
