package main

import "context"

// App is the object bound to the frontend.
type App struct {
	ctx context.Context
}

// NewApp creates a new App.
func NewApp() *App {
	return &App{}
}

// startup is called when the app starts. The context is saved
// so runtime methods can be called later.
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}
