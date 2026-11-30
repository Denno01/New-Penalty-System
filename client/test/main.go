package main

import (
	"fmt"
	"os"

	lua "github.com/yuin/gopher-lua"
)

// Runs the NPS CSP script in a Lua VM against a mocked CSP API.
//
//	go run . prelude.lua ../nps_online.lua scenario.lua
func main() {
	L := lua.NewState()
	defer L.Close()
	for _, f := range os.Args[1:] {
		if err := L.DoFile(f); err != nil {
			fmt.Println("ERROR in", f, ":", err)
			os.Exit(1)
		}
	}
	fmt.Println("OK")
}
