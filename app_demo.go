package main

import (
	"context"

	"like4likes-tool/internal/demo"
	"like4likes-tool/internal/engine"
	"like4likes-tool/internal/selfupdate"
	"like4likes-tool/internal/vault"
)

// newDemoApp builds the app on demo data (L4L_DEMO=1 only): a fresh
// temporary data folder with made-up accounts, and fake like4likes and
// Facebook back ends. The real data folder is never opened.
func newDemoApp() (*App, error) {
	dir, err := demo.Dir()
	if err != nil {
		return nil, err
	}
	store, err := vault.Open(dir)
	if err != nil {
		return nil, err
	}
	d := demo.New()
	if err := d.Seed(store, dir); err != nil {
		return nil, err
	}
	store.Logger().Info("app: demo mode", "dir", dir)
	return newApp(appDeps{
		Store:  store,
		NewAPI: func(token string) likeAPI { return d.APIFor(token) },
		NewRunner: func(ed engine.Deps) runner {
			ed.NewWorker = func(acc vault.Account) engine.Worker { return d.NewWorker(acc) }
			return engine.NewRunner(ed)
		},
		WhoAmI: d.WhoAmI,
		Probe:  d.Probe,
		// Always up to date: the demo never downloads anything.
		CheckUpdate: func(context.Context) (*selfupdate.Release, error) { return nil, nil },
	}), nil
}
