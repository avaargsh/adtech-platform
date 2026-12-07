package reclaim

import (
 "context"
 "errors"
 "testing"
 "time"
)

type fakeStore struct{
 items []Candidate
 listErr error
 calls []Candidate
}
func(f *fakeStore)List(ctx context.Context,tenant string,limit int)([]Candidate,error){
 if tenant!="t"||limit!=3{return nil,errors.New("unexpected list scope")}
 return f.items,f.listErr
}
func(f *fakeStore)Reclaim(ctx context.Context,c Candidate)(string,error){
 f.calls=append(f.calls,c)
 if c.AuctionID=="bad"{return "",errors.New("unavailable")}
 if c.AuctionID=="terminal"{return "consumed",nil}
 return "released",nil
}
func TestSweepBoundaries(t *testing.T){
 f:=&fakeStore{items:[]Candidate{{TenantID:"t",AuctionID:"bad",ImpressionID:"i",Kind:Unissued},{TenantID:"t",AuctionID:"terminal",ImpressionID:"i",Kind:Issued,AuthorizationID:"12345678-1234-4234-8234-123456789abc"},{TenantID:"t",AuctionID:"good",ImpressionID:"i",Kind:Unissued}}}
 w,err:=NewWorker(f,"t",3,time.Second)
 if err!=nil{t.Fatal(err)}
 got,err:=w.Sweep(context.Background())
 if err==nil||got.Listed!=3||got.Released!=1||got.Skipped!=1||got.Failed!=1||len(f.calls)!=3{t.Fatalf("unexpected sweep %+v %v",got,err)}
 f.calls=nil
 f.items=[]Candidate{{TenantID:"other",AuctionID:"a",ImpressionID:"i",Kind:Unissued}}
 got,err=w.Sweep(context.Background())
 if err==nil||len(f.calls)!=0||got.Failed!=1{t.Fatal("cross tenant candidate reached mutation")}
 f.items=nil;f.listErr=errors.New("list failed")
 if _,err:=w.Sweep(context.Background());err==nil{t.Fatal("list failure suppressed")}
 if _,err:=NewWorker(f,"t",101,time.Second);err==nil{t.Fatal("unbounded batch")}
}
