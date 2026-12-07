package configsnapshot

import (
 "bytes"
 "encoding/json"
 "errors"
)

// MaxCanonicalBytes bounds untrusted encoded input before parsing. It
// exceeds the maximum v1 output under the compiler's route and ID limits.
const MaxCanonicalBytes = 64 * 1024

// Restore verifies exact v1 canonical bytes against trusted tenant and
// version metadata. It is not signature verification: callers must obtain
// both expected values from an authenticated authority, not the payload.
// The returned snapshot owns its content independently of raw.
func Restore(expectedTenant,expectedVersion string,raw []byte)(*Snapshot,error){
 if !validID(expectedTenant)||len(expectedVersion)!=71||len(raw)==0||len(raw)>MaxCanonicalBytes{
  return nil,errors.New("invalid snapshot restore bounds")
 }
 var document canonical
 if err:=json.Unmarshal(raw,&document);err!=nil{return nil,errors.New("invalid snapshot document")}
 if document.Format!=format||document.TenantID!=expectedTenant{return nil,errors.New("snapshot identity mismatch")}
 s,err:=Compile(Draft{TenantID:document.TenantID,Routes:document.Routes})
 if err!=nil{return nil,err}
 // Byte equality rejects ambiguous JSON accepted by encoding/json (e.g.
 // duplicate/unknown keys, missing zero fields, aliases, reordered keys,
 // escapes and whitespace). Never normalize persisted content on read.
 if !bytes.Equal(s.canonical,raw){return nil,errors.New("noncanonical snapshot document")}
 if s.version!=expectedVersion{return nil,errors.New("snapshot digest mismatch")}
 return s,nil
}
