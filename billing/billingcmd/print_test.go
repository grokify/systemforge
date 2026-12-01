package billingcmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	payforgestripe "github.com/plexusone/payforge/stripe"
	"github.com/spf13/cobra"
)

func TestPrintCheck(t *testing.T) {
	item := func(s payforgestripe.CheckStatus) payforgestripe.CheckItem {
		return payforgestripe.CheckItem{Name: "webhook endpoint", Status: s, Detail: "some detail"}
	}
	for _, tc := range []struct {
		items []payforgestripe.CheckItem
		fails bool
		want  string
	}{
		{[]payforgestripe.CheckItem{item(payforgestripe.CheckOK)}, false, "test mode: nothing wrong"},
		{[]payforgestripe.CheckItem{item(payforgestripe.CheckUnknown)}, false, "test mode: nothing wrong"},
		{[]payforgestripe.CheckItem{item(payforgestripe.CheckOK), item(payforgestripe.CheckWrong)}, true, "test mode: not set up"},
	} {
		var out bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		err := printCheck(cmd, payforgestripe.CheckReport{Mode: payforgestripe.ModeTest, Items: tc.items})
		if errors.Is(err, ErrCheckFailed) != tc.fails || (err != nil) != tc.fails {
			t.Errorf("%+v: %v", tc.items, err)
		}
		for _, want := range []string{tc.want, "webhook endpoint", "some detail", string(tc.items[0].Status)} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("no %q in %s", want, out.String())
			}
		}
	}
}
