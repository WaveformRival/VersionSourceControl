// The client of the named pipe of the agent (06 §10, 04 §11).

#pragma once

#include <atomic>

#include "AVCSTypes.h"

/**
 * Where the agent is looked for. FromSystem reads the same variables as the Go
 * client; the tests fill the fields themselves.
 */
struct FAVCSAgentEnvironment
{
	/** AVCS_PIPE_NAME; else the pipe is read from agent-endpoint.json. */
	FString PipeName;
	/** The data folder of the agent: AVCS_AGENT_HOME or %LOCALAPPDATA%\AVCS. */
	FString AgentHome;
	/** The folder of avcs-agent.exe; empty: InstallDir of HKCU\Software\AVCS. */
	FString InstallDir;
	/** AVCS_NO_AUTOSTART=1: the agent is never started. */
	bool bNoAutostart = false;

	static FAVCSAgentEnvironment FromSystem();
};

/**
 * Every call opens a connection of its own, so one client may be used by
 * several threads. All of them block: never call on the game thread.
 */
class FAVCSAgentClient
{
public:
	explicit FAVCSAgentClient(FAVCSAgentEnvironment InEnvironment = FAVCSAgentEnvironment::FromSystem());

	/**
	 * Sends a request and waits for its final answer. A missing agent is started.
	 * TimeoutSec is of the whole call, 0 is none; long operations have none
	 * anyway. CancelFlag gives up the wait with CANCELLED.
	 */
	bool Call(const FString& Method, const TSharedRef<FJsonObject>& Params,
		TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError,
		TFunction<void(const TSharedPtr<FJsonObject>&)> OnProgress = nullptr,
		const std::atomic<bool>* CancelFlag = nullptr, float TimeoutSec = 60.f) const;

	/**
	 * events.subscribe on a connection of its own (04 §11.4). Blocks until the
	 * connection is lost or Stop is set; the agent is not started for it.
	 */
	void Listen(const TSharedRef<FJsonObject>& Params, const std::atomic<bool>& Stop, TFunctionRef<void()> OnSubscribed,
		TFunctionRef<void(const FString& Event, const TSharedPtr<FJsonObject>& Data)> OnEvent) const;

	/** agent.hello of the plugin. */
	bool Hello(TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError) const;

	/** Starts the agent when its pipe cannot be opened and waits up to 10 s. */
	bool EnsureAgentRunning(FAVCSError& OutError) const;

private:
	/** The pipe of AVCS_PIPE_NAME or of agent-endpoint.json, else "". */
	FString FindPipeName() const;
	/** Opens the pipe; nullptr when there is no agent behind it. */
	void* OpenPipe() const;

	FAVCSAgentEnvironment Environment;
};
