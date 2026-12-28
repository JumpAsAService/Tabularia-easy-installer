package install

import (
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// awkward has all that means something to YAML, to a shell and to a query.
const awkward = "a\"'`$(b) }], #: \\\n---\nkind: Other\n"

// Whatever is in a value, it is one value: the manifests are as many as they were, with the
// same fields, and it is in them as it was given.
func TestAValueStaysOneValue(t *testing.T) {
	for asset, words := range map[string][]string{
		"clickhouse.yaml": {"@name@", "@memory@", "@keys@"}, "scripts-registry.yaml": {"@keys@"}, "samples-job.yaml": {"VERSION", "@scale@"},
	} {
		plain := must(manifests(asset))
		for _, word := range words {
			got := must(manifests(asset, word, awkward))
			if len(got) != len(plain) {
				t.Fatalf("%s: %d manifests for %s, not %d", asset, len(got), word, len(plain))
			}
			found := 0
			for i := range got {
				found += compare(t, asset+" "+plain[i].GetKind(), plain[i].Object, got[i].Object, word)
			}
			if found == 0 {
				t.Errorf("%s: %s is nowhere", asset, word)
			}
		}
	}
}

func compare(t *testing.T, at string, was, is any, word string) (found int) {
	t.Helper()
	switch was := was.(type) {
	case map[string]any:
		now, _ := is.(map[string]any)
		if len(now) != len(was) {
			t.Fatalf("%s: other fields: %v", at, is)
		}
		for k := range was {
			found += compare(t, at+"."+k, was[k], now[k], word)
		}
	case []any:
		now, _ := is.([]any)
		if len(now) != len(was) {
			t.Fatalf("%s: other items: %v", at, is)
		}
		for i := range was {
			found += compare(t, at, was[i], now[i], word)
		}
	case string:
		if is != strings.ReplaceAll(was, word, awkward) {
			t.Errorf("%s: %q", at, is)
		}
		found = strings.Count(was, word)
	default:
		if !reflect.DeepEqual(was, is) {
			t.Errorf("%s: %v, not %v", at, is, was)
		}
	}
	return found
}

// The chart too: it writes what it is given between quotes.
func TestTheChartKeepsValuesWhole(t *testing.T) {
	kinds := func(o Options, k *Keys) (all []string) {
		t.Helper()
		for _, doc := range strings.Split(must(render(values(o, k, "UTC", 16*gb))), "\n---\n") {
			var u unstructured.Unstructured
			if err := yaml.Unmarshal([]byte(doc), &u.Object); err != nil {
				t.Fatalf("%v in\n%s", err, doc)
			}
			if u.Object != nil {
				all = append(all, u.GetKind()+" "+u.GetName())
			}
		}
		return all
	}
	x := Extras{Storage: {ownStorage}, ClickHouse: {{"where": Elsewhere, "host": "ch.example.com", "port": "8443", "database": "d", "username": "u", "password": "p", "collection": "c"}},
		Scripts: {{"where": Elsewhere, "repository": "r.example.com/x", "username": "me", "ca": "x"}}}
	o, k := opts(), NewKeys("")
	o.Extras = x
	plain := kinds(o, k)

	_, ca, _ := signed(t, nil)
	o.Email = awkward
	*k = Keys{Fernet: awkward, JWT: awkward, Database: awkward, AdminPassword: awkward}
	o.Extras = Extras{Storage: {{"endpoint": "https://s3.example.com/" + awkward, "bucket": awkward, "region": awkward, "accessKey": awkward, "secretKey": awkward}},
		ClickHouse: {{"where": Elsewhere, "host": awkward, "port": "8443", "database": awkward, "username": awkward, "password": awkward, "collection": awkward}},
		Scripts:    {{"where": Elsewhere, "repository": awkward, "username": "me", "ca": must(certificate(ca + "\r---\rkind: Other\r" + ca))}}}
	if got := kinds(o, k); !reflect.DeepEqual(got, plain) {
		t.Errorf("%d manifests, not %d:\n%v\n%v", len(got), len(plain), got, plain)
	}
}

func TestOnlyTheCertificatesAreTaken(t *testing.T) {
	_, ca, _ := signed(t, nil)
	if got, err := certificate(ca); err != nil || got != ca {
		t.Errorf("a good one was changed: %v\n%s", err, got)
	}
	if got, err := certificate(ca + "\rwords: around\r\n" + ca); err != nil || got != ca+ca {
		t.Errorf("%v\n%q", err, got)
	}
	if got, err := certificate(pemHead + "\nAAAA\n-----END CERTIFICATE-----\n"); err == nil {
		t.Errorf("%q", got)
	}
}

func TestAnAddressInAQuery(t *testing.T) {
	if got, want := quoted(`a', b\') --`), `'a\', b\\\') --'`; got != want {
		t.Errorf("%s, not %s", got, want)
	}
	if q := clickhouseTry(Answers{"endpoint": "https://s3.example.com/it's/", "bucket": "data"}); !strings.Contains(q, `url = 'https://s3.example.com/it\'s/data/**`) {
		t.Error(q)
	}
}
