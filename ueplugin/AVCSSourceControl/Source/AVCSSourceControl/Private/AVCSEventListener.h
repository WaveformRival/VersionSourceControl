// The events of the agent about one working copy (06 §8).

#pragma once

#include <atomic>

#include "AVCSAgentClient.h"
#include "Containers/Queue.h"
#include "HAL/Runnable.h"

/**
 * A thread of its own that reads events.subscribe and keeps what it read until
 * the game thread takes it. It never starts the agent: a lost connection is
 * opened again every few seconds.
 */
class FAVCSEventListener : public FRunnable
{
public:
	/** What has come since the last Take. */
	struct FChanges
	{
		/** Absolute paths, normalized. */
		TArray<FString> Paths;
		/** Everything that is cached has to be asked again. */
		bool bAll = false;
		/** The newest counters of the copy, when they changed. */
		TOptional<FAVCSWorkspaceInfo> Info;
	};

	FAVCSEventListener(FAVCSAgentEnvironment InEnvironment, const FAVCSWorkspaceInfo& Workspace, float InReconnectSec = 3.0f);
	/** Stops the thread and waits for it. */
	virtual ~FAVCSEventListener() override;

	const FString& GetWorkspaceId() const { return WorkspaceId; }
	/** One thread only. */
	FChanges Take();

	virtual uint32 Run() override;
	virtual void Stop() override;

private:
	void Handle(const FString& Event, const FJsonObject& Data);

	const FAVCSAgentEnvironment Environment;
	const FString WorkspaceId;
	const FString RootPath;
	const float ReconnectSec;
	TQueue<FString, EQueueMode::Mpsc> Paths;
	std::atomic<bool> bAll{false};
	std::atomic<bool> bStop{false};
	FCriticalSection InfoLock;
	TOptional<FAVCSWorkspaceInfo> Info;
	FEvent* Wake;
	FRunnableThread* Thread = nullptr;
};
