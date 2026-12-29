// Compile-only host. Nothing in this fixture installs or launches the app.
package main

import (
	"context"

	"github.com/egoist/mygo"
	"nelan/internal/mobile/androidvpn"
)

func main() {
	mygo.App.WhenReady(func() {
		go func() { _, _ = androidvpn.Call(context.Background(), `{"op":"snapshot"}`) }()
	})
	_ = mygo.App.Run()
}
