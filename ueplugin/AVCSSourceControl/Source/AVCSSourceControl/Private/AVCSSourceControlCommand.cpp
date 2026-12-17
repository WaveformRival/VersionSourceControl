#include "AVCSSourceControlCommand.h"

#include "Dom/JsonObject.h"
#include "Misc/Guid.h"
#include "Misc/QueuedThreadPool.h"
#include "Misc/ScopeLock.h"

FAVCSSourceControlCommand::FAVCSSourceControlCommand(const FSourceControlOperationRef& InOperation, const FAVCSWorkerRef& InWorker)
	: Operation(InOperation)
	, Worker(InWorker)
	, OpId(FGuid::NewGuid().ToString(EGuidFormats::DigitsWithHyphensLower))
{
}

void FAVCSSourceControlCommand::Start()
{
	Self = AsShared();
	if (GThreadPool != nullptr)
	{
		GThreadPool->AddQueuedWork(this);
	}
	else
	{
		DoThreadedWork();
	}
}

void FAVCSSourceControlCommand::DoThreadedWork()
{
	// Released at the end of the scope, after the last use of this.
	const TSharedPtr<FAVCSSourceControlCommand, ESPMode::ThreadSafe> KeepAlive = MoveTemp(Self);
	bCommandSuccessful = !bCancelled && Worker->Execute(*this);
	bExecuteProcessed = true;
}

void FAVCSSourceControlCommand::Abandon()
{
	const TSharedPtr<FAVCSSourceControlCommand, ESPMode::ThreadSafe> KeepAlive = MoveTemp(Self);
	bCancelled = true;
	bExecuteProcessed = true;
}

void FAVCSSourceControlCommand::ReportProgress(const TSharedPtr<FJsonObject>& Progress)
{
	FString Message;
	if (Progress.IsValid() && Progress->TryGetStringField(TEXT("message"), Message) && !Message.IsEmpty())
	{
		const FScopeLock Lock(&ProgressLock);
		ProgressText = FText::FromString(Message);
	}
}

FText FAVCSSourceControlCommand::GetProgressText() const
{
	const FScopeLock Lock(&ProgressLock);
	return ProgressText;
}
