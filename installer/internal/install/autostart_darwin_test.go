package install

import (
	"strings"
	"testing"
)

func TestLaunchAgentEscapesThePath(t *testing.T) {
	plist, err := launchAgent("/Users/a&b/Applications/KI-Basis.app/Contents/MacOS/ki-basis-launcher")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a&amp;b", "<string>--background</string>", "<key>SuccessfulExit</key><false/>"} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q:\n%s", want, plist)
		}
	}
}
