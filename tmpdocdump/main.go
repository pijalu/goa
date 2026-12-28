package main

import (
	"fmt"
	"sort"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
)

func main() {
	r := core.NewCommandRegistry()
	if err := commands.RegisterAll(r); err != nil {
		panic(err)
	}
	cmds := r.All()
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].Name() < cmds[j].Name() })
	for _, c := range cmds {
		fmt.Printf("%-16s aliases=%v\n    short=%s\n", c.Name(), c.Aliases(), c.ShortHelp())
	}
	fmt.Printf("TOTAL %d\n", len(cmds))
}
