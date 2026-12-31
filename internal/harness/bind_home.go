package harness

// HomeFlag is how `cuejack mcp --client NAME` takes the home of a binding that
// TakesHome: the flag that gives it, the environment variable read when the
// flag is not given ("" for a harness without one), the flag's usage and the home's name in an error. The
// harness's own configuration entry passes the flag, so its name is that
// entry's wire.
type HomeFlag struct {
	Flag, Env, Usage, Noun string
}

// HomeFlagger is a Binding that takes a home (TakesHome) and names its
// flag; every binding that takes a home is one.
type HomeFlagger interface {
	Binding
	HomeFlag() HomeFlag
}
