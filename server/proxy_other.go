//go:build !windows

package main

func ensureHTTPProxy()           {}
func clearHTTPProxy()            {}
func getWindowsProxy() string    { return "" }
func ensureRouteToHost(_ string) {}
