// One operation on its way through the thread pool (06 §3.2).

#pragma once

#include <atomic>

#include "AVCSSourceControlState.h"
#include "AVCSSourceControlWorker.h"
#include "HAL/CriticalSection.h"
#include "ISourceControlProvider.h"
#include "Misc/IQueuedWork.h"

class FJsonObject;

class FAVCSSourceControlCommand : public IQueuedWork, public TSharedFromThis<FAVCSSourceControlCommand, ESPMode::ThreadSafe>
{
public:
	FAVCSSourceControlCommand(const FSourceControlOperationRef& InOperation, const FAVCSWorkerRef& InWorker);

	/** Gives the command to the thread pool; it keeps itself alive until it is done. */
	void Start();

	virtual void DoThreadedWork() override;
	virtual void Abandon() override;

	/** Takes "message" of a progress frame of the agent. Any thread. */
	void ReportProgress(const TSharedPtr<FJsonObject>& Progress);
	FText GetProgressText() const;

	const FSourceControlOperationRef Operation;
	const FAVCSWorkerRef Worker;
	/** Absolute and normalized. */
	TArray<FString> Files;
	/** What the cache knew about the files when the command was made. */
	TMap<FString, FAVCSFileStatus> CachedStatuses;
	FSourceControlOperationComplete OperationCompleteDelegate;
	EConcurrency::Type Concurrency = EConcurrency::Synchronous;
	/** The op_id of the long operations of the agent. */
	const FString OpId;
	std::atomic<bool> bExecuteProcessed{false};
	std::atomic<bool> bCancelled{false};
	/** Written by the worker thread, read after bExecuteProcessed. */
	bool bCommandSuccessful = false;
	FSourceControlResultInfo ResultInfo;
	/** Its messages stay out of the Message Log: the Connect of the provider itself (06 §3.4). */
	bool bQuiet = false;

private:
	mutable FCriticalSection ProgressLock;
	FText ProgressText;
	TSharedPtr<FAVCSSourceControlCommand, ESPMode::ThreadSafe> Self;
};

using FAVCSCommandRef = TSharedRef<FAVCSSourceControlCommand, ESPMode::ThreadSafe>;
using FAVCSCommandPtr = TSharedPtr<FAVCSSourceControlCommand, ESPMode::ThreadSafe>;
