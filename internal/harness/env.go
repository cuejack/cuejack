package harness

// EnvRole marks every executor adapter's environment with RoleExecutor, so
// that Cuejack code started inside an executor session (such as the
// originator MCP server from the owner's harness configuration) knows it.
const (
	EnvRole      = "CUEJACK_ROLE"
	RoleExecutor = "executor"
)

// Bridge environment variables carry the identity the bridge reports with.
const (
	EnvHostSocket  = "CUEJACK_HOST_SOCKET"
	EnvIncarnation = "CUEJACK_SESSION_INCARNATION"
)

// BridgeServer is the MCP server name reserved for the executor bridge in
// every harness. It differs from the originator MCP server ("cuejack") that
// an owner's harness config may define, so the bridge never inherits or
// collides with it.
const BridgeServer = "cuejack_executor"

// Bridge is the executor MCP server a hosted session reports through.
type Bridge struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env,omitempty"`
}

// BridgeEnv is the executor bridge a host hands to its adapter, with the
// session's identity (EnvHostSocket, EnvIncarnation).
type BridgeEnv struct {
	Bridge      Bridge
	Socket      string
	Incarnation string
}

// ServerEnv is the bridge server's environment: the bridge's own env with
// the session's identity, which wins over a same-named bridge entry.
func (be BridgeEnv) ServerEnv() map[string]string {
	env := make(map[string]string, len(be.Bridge.Env)+2)
	for k, v := range be.Bridge.Env {
		env[k] = v
	}
	env[EnvHostSocket] = be.Socket
	env[EnvIncarnation] = be.Incarnation
	return env
}
