package passhash

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	h, err := Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Fatalf("not a PHC argon2id string: %s", h)
	}
	if strings.Contains(h, "correct") {
		t.Fatal("hash contains the password")
	}
	if !Verify("correct horse battery", h) || Verify("correct horse batterz", h) || Verify("", h) {
		t.Fatal("verify decides wrong")
	}
	h2, _ := Hash("correct horse battery")
	if h == h2 {
		t.Fatal("two hashes of one password are equal: the salt is missing")
	}
	if NeedsRehash(h) {
		t.Fatal("a fresh hash needs no rehash")
	}
}

func TestBounds(t *testing.T) {
	if _, err := Hash("short"); err != ErrTooShort {
		t.Fatalf("short: %v", err)
	}
	if _, err := Hash(strings.Repeat("x", MaxLength+1)); err != ErrTooLong {
		t.Fatalf("long: %v", err)
	}
	if Check("ünïcödé-pässwört") != nil {
		t.Fatal("unicode password refused")
	}
}

func TestDamagedHashNeverVerifies(t *testing.T) {
	for _, h := range []string{"", "plain", "$argon2id$v=19$m=999999999,t=3,p=4$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "$bcrypt$x$y$z$w$v"} {
		if Verify("whatever it is", h) {
			t.Errorf("verified against %q", h)
		}
	}
}

func TestOldParametersAskForRehash(t *testing.T) {
	if !NeedsRehash("$argon2id$v=19$m=1024,t=1,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA") {
		t.Fatal("weaker parameters must ask for a rehash")
	}
}

// ctx is one binary: every hook loads this package, and only the server checks
// passwords. A hash made while the package loads cost each of them 64 MiB and
// 19 ms. The runtime reports what the initialisation of a package allocated, so
// this starts the test binary once more without a test and reads that line.
// A package that does nothing while loading may have no line at all.
func TestLoadingThePackageHashesNothing(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "GODEBUG=inittrace=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("start the test binary: %v\n%s", err, out)
	}
	if !regexp.MustCompile(`(?m)^init \S+ @`).Match(out) {
		t.Fatalf("the runtime reported no initialisation:\n%s", out)
	}
	m := regexp.MustCompile(`(?m)^init \S+/internal/passhash @.*, (\d+) bytes, \d+ allocs$`).FindSubmatch(out)
	if m == nil {
		return
	}
	if bytes, _ := strconv.Atoi(string(m[1])); bytes > 1<<20 {
		t.Fatalf("loading the package allocated %d bytes; it hashes something a hook never uses", bytes)
	}
}

// Burn has to do the work of a real check: the same parameters as a new hash,
// and one hash that stays, because making it again would double the time.
func TestBurnChecksAgainstOneRealHash(t *testing.T) {
	Warm()
	h := dummy()
	if _, err := parse(h); err != nil || NeedsRehash(h) {
		t.Fatalf("the dummy is not a hash of the current strength: %q, %v", h, err)
	}
	Burn("some password")
	Burn(strings.Repeat("x", MaxLength+1))
	if dummy() != h {
		t.Fatal("the dummy was made twice")
	}
}
