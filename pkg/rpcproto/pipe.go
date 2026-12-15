package rpcproto

// PipePrefix is the start of the name of the agent's pipe; the SID of the
// current Windows user follows (04 §11.1).
const PipePrefix = `\\.\pipe\avcs-agent-`

// PipeName returns the name of the pipe of the agent of the user with the given SID.
func PipeName(sid string) string {
	return PipePrefix + sid
}

// Names of the environment variables of 04 §1 that tests use to run the
// agent and its clients in isolation. They are not set in production.
const (
	EnvAgentHome    = "AVCS_AGENT_HOME"
	EnvPipeName     = "AVCS_PIPE_NAME"
	EnvNoAutostart  = "AVCS_NO_AUTOSTART"
	EnvCredsStorage = "AVCS_CREDS" //nolint:gosec // G101: the name of a variable, not a credential
)

// EndpointFileName is the name of the file in the agent home that tells
// clients how to reach a running agent.
const EndpointFileName = "agent-endpoint.json"

// AgentExeName is the name of the agent's executable in the install directory.
const AgentExeName = "avcs-agent.exe"
