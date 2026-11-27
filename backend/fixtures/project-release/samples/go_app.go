package main
import ("net/http"; "io")
func main(){http.HandleFunc("/health",func(w http.ResponseWriter,r *http.Request){w.Header().Set("Content-Type","application/json");io.WriteString(w,`{"runtime":"go","version":"v1","scope":"container-sample"}`)});if err:=http.ListenAndServe(":8080",nil);err!=nil{panic(err)}}
