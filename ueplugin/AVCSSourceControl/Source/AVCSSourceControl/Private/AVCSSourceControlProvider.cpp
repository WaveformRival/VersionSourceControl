#include "AVCSSourceControlProvider.h"

#include "AVCSAgentClient.h"
#include "Async/Async.h"
#include "ISourceControlLabel.h"
#include "Logging/MessageLog.h"
#include "Misc/Paths.h"
#include "Misc/ScopedSlowTask.h"
#include "SAVCSSourceControlSettings.h"
#include "SourceControlHelpers.h"
#include "SourceControlOperations.h"
#include "Misc/QueuedThreadPool.h"

#define LOCTEXT_NAMESPACE "AVCSSourceControl"

namespace
{
	const FName ConnectName(TEXT("Connect"));
	const FName SyncName(TEXT("Sync"));
	const FName CheckInName(TEXT("CheckIn"));
	const FName MessageLogName(TEXT("SourceControl"));
	constexpr double CloseTimeoutSec = 5.0;
	constexpr float WaitStepSec = 0.01f;
}

FAVCSSourceControlProvider::FAVCSSourceControlProvider()
	: CancelSender([](const FString& OpId)
	{
		const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
		Params->SetStringField(TEXT("op_id"), OpId);
		TSharedPtr<FJsonObject> Result;
		FAVCSError Error;
		// An operation that has finished meanwhile is not an error for the user.
		FAVCSAgentClient().Call(TEXT("ops.cancel"), Params, Result, Error);
	})
{
}

void FAVCSSourceControlProvider::RegisterWorker(const FName& OperationName, const FGetAVCSWorker& Factory)
{
	Workers.Add(OperationName, Factory);
}

void FAVCSSourceControlProvider::SetConnected(bool bInConnected)
{
	bConnected = bInConnected;
}

void FAVCSSourceControlProvider::SetCancelSender(TFunction<void(const FString&)> InSender)
{
	CancelSender = MoveTemp(InSender);
}

void FAVCSSourceControlProvider::Init(bool bForceConnection)
{
}

void FAVCSSourceControlProvider::Close()
{
	for (const FAVCSCommandRef& Command : Commands)
	{
		if (!Command->bExecuteProcessed)
		{
			Cancel(Command);
			if (GThreadPool != nullptr && GThreadPool->RetractQueuedWork(&Command.Get()))
			{
				Command->Abandon();
			}
		}
	}
	// A command that does not stop in time keeps itself alive until it does.
	const double Deadline = FPlatformTime::Seconds() + CloseTimeoutSec;
	const auto Running = [this]()
	{
		return Commands.ContainsByPredicate([](const FAVCSCommandRef& Command) { return !Command->bExecuteProcessed; });
	};
	while (Running() && FPlatformTime::Seconds() < Deadline)
	{
		FPlatformProcess::Sleep(WaitStepSec);
	}
	Commands.Reset();
	bConnected = false;
}

const FName& FAVCSSourceControlProvider::GetName() const
{
	static const FName Name(TEXT("AVCS"));
	return Name;
}

FText FAVCSSourceControlProvider::GetStatusText() const
{
	return LOCTEXT("StatusNotConnected", "AVCS: не подключено");
}

TMap<ISourceControlProvider::EStatus, FString> FAVCSSourceControlProvider::GetStatus() const
{
	TMap<EStatus, FString> Status;
	Status.Add(EStatus::Enabled, TEXT("Yes"));
	Status.Add(EStatus::Connected, bConnected ? TEXT("Yes") : TEXT("No"));
	return Status;
}

bool FAVCSSourceControlProvider::IsEnabled() const
{
	return true;
}

bool FAVCSSourceControlProvider::IsAvailable() const
{
	return bConnected;
}

bool FAVCSSourceControlProvider::QueryStateBranchConfig(const FString& ConfigSrc, const FString& ConfigDest)
{
	return false;
}

void FAVCSSourceControlProvider::RegisterStateBranches(const TArray<FString>& BranchNames, const FString& ContentRoot)
{
}

int32 FAVCSSourceControlProvider::GetStateBranchIndex(const FString& BranchName) const
{
	return INDEX_NONE;
}

bool FAVCSSourceControlProvider::GetStateBranchAtIndex(int32 BranchIndex, FString& OutBranchName) const
{
	return false;
}

ECommandResult::Type FAVCSSourceControlProvider::GetState(const TArray<FString>& InFiles, TArray<FSourceControlStateRef>& OutState, EStateCacheUsage::Type InStateCacheUsage)
{
	return ECommandResult::Failed;
}

ECommandResult::Type FAVCSSourceControlProvider::GetState(const TArray<FSourceControlChangelistRef>& InChangelists, TArray<FSourceControlChangelistStateRef>& OutState, EStateCacheUsage::Type InStateCacheUsage)
{
	return ECommandResult::Failed;
}

TArray<FSourceControlStateRef> FAVCSSourceControlProvider::GetCachedStateByPredicate(TFunctionRef<bool(const FSourceControlStateRef&)> Predicate) const
{
	return {};
}

FDelegateHandle FAVCSSourceControlProvider::RegisterSourceControlStateChanged_Handle(const FSourceControlStateChanged::FDelegate& SourceControlStateChanged)
{
	return OnStateChanged.Add(SourceControlStateChanged);
}

void FAVCSSourceControlProvider::UnregisterSourceControlStateChanged_Handle(FDelegateHandle Handle)
{
	OnStateChanged.Remove(Handle);
}

ECommandResult::Type FAVCSSourceControlProvider::Execute(const FSourceControlOperationRef& InOperation, FSourceControlChangelistPtr InChangelist, const TArray<FString>& InFiles, EConcurrency::Type InConcurrency, const FSourceControlOperationComplete& InOperationCompleteDelegate)
{
	const FName Name = InOperation->GetName();
	const FGetAVCSWorker* Factory = Workers.Find(Name);
	if (!IsEnabled() || Factory == nullptr)
	{
		return Reject(InOperation, InOperationCompleteDelegate, FText::Format(
			LOCTEXT("UnsupportedOperation", "AVCS не выполняет операцию «{0}»"), FText::FromName(Name)));
	}

	TArray<FString> Files = SourceControlHelpers::AbsoluteFilenames(InFiles);
	for (FString& File : Files)
	{
		FPaths::NormalizeFilename(File);
	}

	if (Name != ConnectName && !bConnected
		&& ISourceControlProvider::Execute(ISourceControlOperation::Create<FConnect>(), EConcurrency::Synchronous) != ECommandResult::Succeeded)
	{
		return Reject(InOperation, InOperationCompleteDelegate,
			LOCTEXT("NotConnected", "Нет подключения к AVCS"));
	}

	const FAVCSCommandRef Command = MakeShared<FAVCSSourceControlCommand, ESPMode::ThreadSafe>(InOperation, Factory->Execute());
	Command->Files = MoveTemp(Files);
	Command->OperationCompleteDelegate = InOperationCompleteDelegate;
	Command->Concurrency = InConcurrency;
	Commands.Add(Command);
	Command->Start();

	// The result of an asynchronous operation comes with the delegate, from Tick.
	return InConcurrency == EConcurrency::Synchronous ? WaitFor(Command) : ECommandResult::Succeeded;
}

ECommandResult::Type FAVCSSourceControlProvider::Reject(const FSourceControlOperationRef& Operation,
	const FSourceControlOperationComplete& Delegate, const FText& Error) const
{
	FMessageLog(MessageLogName).Error(Error);
	Operation->AddErrorMessge(Error);
	// The caller of an operation waits for the delegate even when it fails.
	Delegate.ExecuteIfBound(Operation, ECommandResult::Failed);
	return ECommandResult::Failed;
}

ECommandResult::Type FAVCSSourceControlProvider::WaitFor(const FAVCSCommandRef& Command)
{
	{
		// FScopedSourceControlProgress cannot change its text, so the progress of
		// the agent is shown by a slow task.
		const FText Text = Command->Operation->GetInProgressString();
		FScopedSlowTask Progress(0.0f, Text);
		if (!Text.IsEmpty())
		{
			Progress.MakeDialog(CanCancelOperation(Command->Operation));
		}
		while (Commands.Contains(Command))
		{
			Tick();
			const FText Now = Command->GetProgressText();
			Progress.EnterProgressFrame(0.0f, Now.IsEmpty() ? Text : Now);
			if (Progress.ShouldCancel() && !Command->bCancelled && CanCancelOperation(Command->Operation))
			{
				Cancel(Command);
			}
			FPlatformProcess::Sleep(WaitStepSec);
		}
	}
	if (Command->bCommandSuccessful)
	{
		return ECommandResult::Succeeded;
	}
	return Command->bCancelled ? ECommandResult::Cancelled : ECommandResult::Failed;
}

void FAVCSSourceControlProvider::Finish(const FAVCSCommandRef& Command)
{
	if (Command->Worker->UpdateStates())
	{
		OnStateChanged.Broadcast();
	}
	FMessageLog Log(MessageLogName);
	for (const FText& Error : Command->ResultInfo.ErrorMessages)
	{
		Log.Error(Error);
	}
	for (const FText& Info : Command->ResultInfo.InfoMessages)
	{
		Log.Info(Info);
	}
	Command->Operation->AppendResultInfo(Command->ResultInfo);
	const ECommandResult::Type Result = Command->bCommandSuccessful ? ECommandResult::Succeeded
		: Command->bCancelled ? ECommandResult::Cancelled : ECommandResult::Failed;
	Command->OperationCompleteDelegate.ExecuteIfBound(Command->Operation, Result);
}

void FAVCSSourceControlProvider::Cancel(const FAVCSCommandRef& Command)
{
	Command->bCancelled = true;
	Async(EAsyncExecution::ThreadPool, [Send = CancelSender, OpId = Command->OpId]() { Send(OpId); });
}

bool FAVCSSourceControlProvider::CanExecuteOperation(const FSourceControlOperationRef& InOperation) const
{
	return Workers.Contains(InOperation->GetName());
}

bool FAVCSSourceControlProvider::CanCancelOperation(const FSourceControlOperationRef& InOperation) const
{
	return InOperation->GetName() == SyncName || InOperation->GetName() == CheckInName;
}

void FAVCSSourceControlProvider::CancelOperation(const FSourceControlOperationRef& InOperation)
{
	if (!CanCancelOperation(InOperation))
	{
		return;
	}
	for (const FAVCSCommandRef& Command : Commands)
	{
		if (Command->Operation == InOperation && !Command->bExecuteProcessed)
		{
			Cancel(Command);
		}
	}
}

TArray<TSharedRef<ISourceControlLabel>> FAVCSSourceControlProvider::GetLabels(const FString& InMatchingSpec) const
{
	return {};
}

TArray<FSourceControlChangelistRef> FAVCSSourceControlProvider::GetChangelists(EStateCacheUsage::Type InStateCacheUsage)
{
	return {};
}

bool FAVCSSourceControlProvider::UsesLocalReadOnlyState() const
{
	// Follows enforce_readonly of the working copy once there is one.
	return false;
}

bool FAVCSSourceControlProvider::UsesChangelists() const
{
	return false;
}

bool FAVCSSourceControlProvider::UsesUncontrolledChangelists() const
{
	return false;
}

bool FAVCSSourceControlProvider::UsesCheckout() const
{
	return true;
}

bool FAVCSSourceControlProvider::UsesFileRevisions() const
{
	return true;
}

bool FAVCSSourceControlProvider::UsesSnapshots() const
{
	return false;
}

bool FAVCSSourceControlProvider::AllowsDiffAgainstDepot() const
{
	return true;
}

TOptional<bool> FAVCSSourceControlProvider::IsAtLatestRevision() const
{
	return TOptional<bool>();
}

TOptional<int> FAVCSSourceControlProvider::GetNumLocalChanges() const
{
	return TOptional<int>();
}

void FAVCSSourceControlProvider::Tick()
{
	// One at a time and out of the queue first: a delegate may execute an
	// operation and so come back here.
	for (;;)
	{
		const int32 Index = Commands.IndexOfByPredicate([](const FAVCSCommandRef& Command) { return Command->bExecuteProcessed.load(); });
		if (Index == INDEX_NONE)
		{
			return;
		}
		const FAVCSCommandRef Command = Commands[Index];
		Commands.RemoveAt(Index);
		Finish(Command);
	}
}

TSharedRef<SWidget> FAVCSSourceControlProvider::MakeSettingsWidget() const
{
	return SNew(SAVCSSourceControlSettings);
}

#undef LOCTEXT_NAMESPACE
