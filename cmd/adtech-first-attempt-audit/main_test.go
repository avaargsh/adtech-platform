package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestAuditCommandRejectsInvalidInvocationWithoutOutput(t *testing.T){
	for _,tc:=range []struct{args []string;dsn string}{
		{[]string{}, "secret-dsn"},
		{[]string{"-tenant","t"}, ""},
		{[]string{"-tenant","t","-after-auction","a"}, "secret-dsn"},
		{[]string{"-tenant","t","extra"}, "secret-dsn"},
		{[]string{"-tenant","t","-min-age-seconds","60"}, "secret-dsn"},
	}{
		var out,err bytes.Buffer
		if code:=run(context.Background(),tc.args,tc.dsn,&out,&err);code!=2||out.Len()!=0||strings.Contains(err.String(),tc.dsn)&&tc.dsn!=""{
			t.Fatalf("invalid invocation code=%d stdout=%q stderr=%q",code,out.String(),err.String())
		}
	}
}
