package demoweb

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConsoleAssets(t *testing.T) {
	read := func(context.Context) (string,error) { t.Fatal("static route read database"); return "",nil }
	h := NewHandler(read,func(context.Context,string,string)(string,error){return read(context.Background())})
	for _,tc := range []struct{path,typ,body string}{
		{"/","text/html","Budget &amp; Billing"},
		{"/assets/console.css","text/css","section"},
		{"/assets/console.js","text/javascript","/api/v1/budget"},
	}{
		w:=httptest.NewRecorder()
		h.ServeHTTP(w,httptest.NewRequest("GET","http://"+Host+tc.path,nil))
		if w.Code!=200||!strings.HasPrefix(w.Header().Get("Content-Type"),tc.typ)||!strings.Contains(w.Body.String(),tc.body)||strings.Contains(w.Header().Get("Content-Security-Policy"),"unsafe-inline"){t.Fatalf("bad asset %s: %d",tc.path,w.Code)}
	}
	w:=httptest.NewRecorder()
	h.ServeHTTP(w,httptest.NewRequest("GET","http://evil.example/",nil))
	if w.Code!=403{t.Fatal("asset origin bypass")}
}
