package pluginsdk

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Whatever stands in a password, no piece of it becomes a host or path to join on.
func TestNoIdentifierHoldsAPieceOfAPassword(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a repeatable test
	pick := func(l []string) string { return l[rnd.IntN(len(l))] }
	users := []string{"admin", "svc.loki", "ops@corp.example.com", "", "u_1"}
	separators := []string{"/", "?", "#", "@", ":", ";", ",", "%", "\\", "&", "=", "[", "]", "+", "//", ".", "{", "}", "$", "${", "'", `"`, "(", " "}
	pieces := []string{"S3cr3tAA", "77", "S3cr3tBB", "4711", "S3cr3tCC"}
	hosts := []string{"loki:3100", "loki.example.com:3100", "10.0.0.5:3100", "[fd00::1]:3100", "loki.monitoring.svc:3100/path", "h1.example.com:1,h2.example.com:2/db", `h\inst`}
	schemes := []string{"http://", "https://", "postgres://", "mongodb://", "jdbc:postgresql://", "jdbc:sqlserver://", "jdbc:oracle:thin:", "ssh://", "tcp:", "//", ""}
	for range 200000 {
		password := pick(pieces)
		for range rnd.IntN(3) {
			password += pick(separators) + pick(pieces)
		}
		address := pick(schemes) + pick(users) + ":" + password + "@" + pick(hosts)
		host, _ := HostIdentifier(address)
		repository, _ := RepositoryIdentifier(address)
		if strings.Contains(strings.ToLower(host.Value+repository.Value), "s3cr3t") {
			t.Fatalf("%q gives %q and %q", address, host.Value, repository.Value)
		}
	}
	for address, want := range map[string]string{
		"jdbc:oracle:thin:u/p4ss@tcps://h.example.com:2484/shop": "h.example.com:2484",
		"jdbc:oracle:thin:@h.example.com:1521:XE":                "",
		"tcp:h.example.com,1433":                                 "",
		`jdbc:sqlserver://h.example.com\inst`:                    "",
		"http://${host}:3100":                                    "",
		"//u:p4ss@h.example.com:3100":                            "",
	} {
		host, _ := HostIdentifier(address)
		assert.Equal(t, want, host.Value, "%q", address)
	}
}
