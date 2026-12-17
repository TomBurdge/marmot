package main

import (
	pluginsdk "github.com/marmotdata/plugin-sdk"

	"github.com/marmotdata/marmot/plugins/hoglake/hoglake"
)

func main() {
	pluginsdk.Serve(&pluginsdk.ServeConfig{
		Meta:   hoglake.Meta(),
		Source: &hoglake.Source{},
	})
}
