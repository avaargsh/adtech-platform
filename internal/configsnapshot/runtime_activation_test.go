package configsnapshot

import (
 "reflect"
 "strings"
 "testing"
)

func TestActivationWorkerSet(t *testing.T){
 input:=[]string{"worker-z","worker-A","worker-0"}
 want:=[]string{"worker-0","worker-A","worker-z"}
 got,err:=activationWorkers(input)
 if err!=nil||!reflect.DeepEqual(got,want){t.Fatalf("normalize %v %v",got,err)}
 if !reflect.DeepEqual(input,[]string{"worker-z","worker-A","worker-0"}){t.Fatal("mutated caller worker set")}
 got[0]="changed"
 if input[0]!="worker-z"{t.Fatal("worker set aliases caller memory")}
 tooMany:=make([]string,33)
 for _,bad:=range [][]string{nil,{},{"worker-a","worker-a"},{""},{"invalid worker"},{strings.Repeat("x",129)},tooMany}{
  if v,err:=activationWorkers(bad);err==nil||v!=nil{t.Fatalf("accepted invalid worker set %v",bad)}
 }
}
