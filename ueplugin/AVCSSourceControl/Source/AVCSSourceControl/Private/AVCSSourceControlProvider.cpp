#include "AVCSSourceControlProvider.h"

#include "AVCSAgentClient.h"
#include "Async/Async.h"
#include "Interfaces/IPluginManager.h"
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
	constexpr double RefreshPeriodSec = 10.0;
	constexpr double EventsPeriodSec = 1.0;
	constexpr int32 StatusBatch = 2000;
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
	, AgentCall([](const FString& Method, const TSharedRef<FJsonObject>& Params,
		TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError, TFunction<void(const TSharedPtr<FJsonObject>&)> OnProgress)
	{
		return FAVCSAgentClient().Call(Method, Params, OutResult, OutError, MoveTemp(OnProgress));
	})
{
	const TSharedPtr<IPlugin> Plugin = IPluginManager::Get().FindPlugin(TEXT("AVCSSourceControl"));
	PluginVersion = Plugin.IsValid() ? Plugin->GetDescriptor().VersionName : FString(TEXT("unknown"));
}

void FAVCSSourceControlProvider::RegisterWorker(const FName& OperationName, const FGetAVCSWorker& Factory)
{
	Workers.Add(OperationName, Factory);
}

void FAVCSSourceControlProvider::SetConnection(bool bInConnected, const FAVCSWorkspaceInfo& Info,
	const FString& InAgentVersion, const FText& Error)
{
	bConnected = bInConnected;
	Workspace = Info;
	AgentVersion = InAgentVersion;
	LastError = Error;
	LastRefresh = FPlatformTime::Seconds();
	if (!bConnected || (Listener.IsValid() && Listener->GetWorkspaceId() != Info.Id))
	{
		Listener.Reset();
	}
}

void FAVCSSourceControlProvider::StartListening(const FAVCSAgentEnvironment& Environment)
{
	if (bConnected && !Listener.IsValid())
	{
		Listener = MakeUnique<FAVCSEventListener>(Environment, Workspace);
	}
}

FAVCSStateRef FAVCSSourceControlProvider::GetStateInternal(const FString& File)
{
	if (const FAVCSStateRef* State = StateCache.Find(File))
	{
		return *State;
	}
	return StateCache.Add(File, MakeShared<FAVCSSourceControlState, ESPMode::ThreadSafe>(File));
}

void FAVCSSourceControlProvider::SetCancelSender(TFunction<void(const FString&)> InSender)
{
	CancelSender = MoveTemp(InSender);
}

void FAVCSSourceControlProvider::Init(bool bForceConnection)
{
	if (bForceConnection && !bConnected)
	{
		ISourceControlProvider::Execute(ISourceControlOperation::Create<FConnect>(), EConcurrency::Synchronous);
	}
}

void FAVCSSourceControlProvider::Close()
{
	Listener.Reset();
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
	StateCache.Reset();
	bConnected = false;
	NextConnect = 0.0;
	// The caller of an operation waits for the delegate even when it fails.
	for (const FDeferred& Waiting : TArray<FDeferred>(MoveTemp(Deferred)))
	{
		Reject(Waiting.Operation, Waiting.Delegate, ConnectionError(), false);
	}
}

const FName& FAVCSSourceControlProvider::GetName() const
{
	static const FName Name(TEXT("AVCS"));
	return Name;
}

FText FAVCSSourceControlProvider::GetStatusText() const
{
	if (!bConnected)
	{
		return LastError.IsEmpty() ? LOCTEXT("StatusNotConnected", "AVCS: не подключено") : LastError;
	}
	return FText::Format(LOCTEXT("StatusConnected",
		"Агент: подключён (версия {0})\nСервер: {1} ({2}), связь: {3}\nРепозиторий: {4}, ветка: {5}\nРабочая копия: {6}\nВходящих изменений: {7}, локальных: {8}"),
		{
			FText::FromString(AgentVersion), FText::FromString(Workspace.ServerUrl), FText::FromString(Workspace.UserLogin),
			Workspace.Connection == TEXT("online") ? LOCTEXT("Online", "есть") : LOCTEXT("Offline", "нет"),
			FText::FromString(Workspace.Repo), FText::FromString(Workspace.Branch), FText::FromString(Workspace.RootPath),
			Workspace.IncomingCount, Workspace.ChangeCount
		});
}

TMap<ISourceControlProvider::EStatus, FString> FAVCSSourceControlProvider::GetStatus() const
{
	TMap<EStatus, FString> Status;
	Status.Add(EStatus::Enabled, TEXT("Yes"));
	Status.Add(EStatus::Connected, bConnected ? TEXT("Yes") : TEXT("No"));
	Status.Add(EStatus::PluginVersion, PluginVersion);
	if (bConnected)
	{
		Status.Add(EStatus::User, Workspace.UserLogin);
		Status.Add(EStatus::Repository, Workspace.Repo);
		Status.Add(EStatus::Remote, Workspace.ServerUrl);
		Status.Add(EStatus::Branch, Workspace.Branch);
		Status.Add(EStatus::WorkspacePath, Workspace.RootPath);
	}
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

#if ENGINE_MINOR_VERSION >= 7
bool FAVCSSourceControlProvider::GetStateBranchAtIndex(int32 BranchIndex, FString& OutBranchName) const
{
	return false;
}

#endif
ECommandResult::Type FAVCSSourceControlProvider::GetState(const TArray<FString>& InFiles, TArray<FSourceControlStateRef>& OutState, EStateCacheUsage::Type InStateCacheUsage)
{
	TArray<FString> Files = SourceControlHelpers::AbsoluteFilenames(InFiles);
	for (FString& File : Files)
	{
		FPaths::NormalizeFilename(File);
	}
	if (InStateCacheUsage == EStateCacheUsage::ForceUpdate)
	{
		ISourceControlProvider::Execute(ISourceControlOperation::Create<FUpdateStatus>(), Files, EConcurrency::Synchronous);
	}
	for (const FString& File : Files)
	{
		OutState.Add(GetStateInternal(File));
	}
	return ECommandResult::Succeeded;
}

ECommandResult::Type FAVCSSourceControlProvider::GetState(const TArray<FSourceControlChangelistRef>& InChangelists, TArray<FSourceControlChangelistStateRef>& OutState, EStateCacheUsage::Type InStateCacheUsage)
{
	return ECommandResult::Failed;
}

TArray<FSourceControlStateRef> FAVCSSourceControlProvider::GetCachedStateByPredicate(TFunctionRef<bool(const FSourceControlStateRef&)> Predicate) const
{
	TArray<FSourceControlStateRef> States;
	for (const auto& Pair : StateCache)
	{
		const FSourceControlStateRef State = Pair.Value;
		if (Predicate(State))
		{
			States.Add(State);
		}
	}
	return States;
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

	if (Name != ConnectName && !bConnected)
	{
		// The editor sends UpdateStatus all the time without looking at IsAvailable:
		// a Connect of its own for each would hang it while the agent is down (06 §3.4).
		const bool bSynchronous = InConcurrency == EConcurrency::Synchronous;
		const FAVCSCommandPtr Connect = ConnectInBackground();
		if (!Connect.IsValid())
		{
			return Reject(InOperation, InOperationCompleteDelegate, ConnectionError(), bSynchronous);
		}
		if (!bSynchronous)
		{
			Deferred.Add(FDeferred{InOperation, MoveTemp(Files), InOperationCompleteDelegate});
			return ECommandResult::Succeeded;
		}
		if (WaitFor(Connect.ToSharedRef(), true) == ECommandResult::Cancelled && !bConnected)
		{
			InOperationCompleteDelegate.ExecuteIfBound(InOperation, ECommandResult::Cancelled);
			return ECommandResult::Cancelled;
		}
		if (!bConnected)
		{
			return Reject(InOperation, InOperationCompleteDelegate, ConnectionError());
		}
	}

	const FAVCSCommandRef Command = MakeShared<FAVCSSourceControlCommand, ESPMode::ThreadSafe>(InOperation, Factory->Execute());
	Command->Files = MoveTemp(Files);
	for (const FString& File : Command->Files)
	{
		// The cache is of the game thread: the workers get a copy.
		if (const FAVCSStateRef* State = StateCache.Find(File))
		{
			Command->CachedStatuses.Add(File, (*State)->Status);
		}
	}
	Command->OperationCompleteDelegate = InOperationCompleteDelegate;
	Command->Concurrency = InConcurrency;
	Commands.Add(Command);
	Command->Start();

	// The result of an asynchronous operation comes with the delegate, from Tick.
	return InConcurrency == EConcurrency::Synchronous ? WaitFor(Command) : ECommandResult::Succeeded;
}

ECommandResult::Type FAVCSSourceControlProvider::Reject(const FSourceControlOperationRef& Operation,
	const FSourceControlOperationComplete& Delegate, const FText& Error, bool bLog) const
{
	if (bLog)
	{
		FMessageLog(MessageLogName).Error(Error);
	}
	Operation->AddErrorMessge(Error);
	// The caller of an operation waits for the delegate even when it fails.
	Delegate.ExecuteIfBound(Operation, ECommandResult::Failed);
	return ECommandResult::Failed;
}

ECommandResult::Type FAVCSSourceControlProvider::WaitFor(const FAVCSCommandRef& Command, bool bLeaveOnCancel)
{
	{
		// FScopedSourceControlProgress cannot change its text, so the progress of
		// the agent is shown by a slow task.
		const FText Text = Command->Operation->GetInProgressString();
		FScopedSlowTask Progress(0.0f, Text);
		if (!Text.IsEmpty())
		{
			Progress.MakeDialog(bLeaveOnCancel || CanCancelOperation(Command->Operation));
		}
		while (Commands.Contains(Command))
		{
			Tick();
			const FText Now = Command->GetProgressText();
			Progress.EnterProgressFrame(0.0f, Now.IsEmpty() ? Text : Now);
			if (Progress.ShouldCancel())
			{
				if (bLeaveOnCancel)
				{
					return ECommandResult::Cancelled;
				}
				if (!Command->bCancelled && CanCancelOperation(Command->Operation))
				{
					Cancel(Command);
				}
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
	if (Command->Operation->GetName() == ConnectName)
	{
		NextConnect = bConnected ? 0.0 : FPlatformTime::Seconds() + ConnectRetrySec;
	}
	if (!Command->bQuiet)
	{
		FMessageLog Log(MessageLogName);
		for (const FText& Error : Command->ResultInfo.ErrorMessages)
		{
			Log.Error(Error);
		}
		for (const FText& Info : Command->ResultInfo.InfoMessages)
		{
			Log.Info(Info);
		}
	}
	Command->Operation->AppendResultInfo(Command->ResultInfo);
	const ECommandResult::Type Result = Command->bCommandSuccessful ? ECommandResult::Succeeded
		: Command->bCancelled ? ECommandResult::Cancelled : ECommandResult::Failed;
	Command->OperationCompleteDelegate.ExecuteIfBound(Command->Operation, Result);
}

bool FAVCSSourceControlProvider::IsConnecting() const
{
	// Until Tick finishes it: its result is not in the provider before.
	return Commands.ContainsByPredicate([](const FAVCSCommandRef& Command) { return Command->Operation->GetName() == ConnectName; });
}

FAVCSCommandPtr FAVCSSourceControlProvider::ConnectInBackground()
{
	if (const FAVCSCommandRef* Running = Commands.FindByPredicate(
		[](const FAVCSCommandRef& Command) { return Command->Operation->GetName() == ConnectName; }))
	{
		return *Running;
	}
	const FGetAVCSWorker* Factory = Workers.Find(ConnectName);
	if (Factory == nullptr || FPlatformTime::Seconds() < NextConnect)
	{
		return nullptr;
	}
	const FAVCSCommandRef Command = MakeShared<FAVCSSourceControlCommand, ESPMode::ThreadSafe>(
		ISourceControlOperation::Create<FConnect>(), Factory->Execute());
	Command->Concurrency = EConcurrency::Asynchronous;
	// Its error is in the status of the provider; once in 30 s in the log would be noise.
	Command->bQuiet = true;
	Commands.Add(Command);
	Command->Start();
	return Command;
}

void FAVCSSourceControlProvider::RunDeferred()
{
	if (Deferred.IsEmpty() || IsConnecting())
	{
		return;
	}
	// Out of the member first: a delegate may execute an operation and so come back here.
	for (FDeferred& Waiting : TArray<FDeferred>(MoveTemp(Deferred)))
	{
		if (bConnected)
		{
			Execute(Waiting.Operation, nullptr, Waiting.Files, EConcurrency::Asynchronous, Waiting.Delegate);
		}
		else
		{
			Reject(Waiting.Operation, Waiting.Delegate, ConnectionError(), false);
		}
	}
}

FText FAVCSSourceControlProvider::ConnectionError() const
{
	return LastError.IsEmpty() ? LOCTEXT("NotConnected", "Нет подключения к AVCS") : LastError;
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
	return Workspace.bEnforceReadonly;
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
	return bConnected ? TOptional<bool>(Workspace.IncomingCount == 0) : TOptional<bool>();
}

TOptional<int> FAVCSSourceControlProvider::GetNumLocalChanges() const
{
	return bConnected ? TOptional<int>(Workspace.ChangeCount) : TOptional<int>();
}

void FAVCSSourceControlProvider::RefreshWorkspace()
{
	if (Refresh.IsValid())
	{
		if (!Refresh.IsReady())
		{
			return;
		}
		const TSharedPtr<FJsonObject> Info = Refresh.Get();
		Refresh.Reset();
		if (bConnected && Info.IsValid())
		{
			Workspace = FAVCSWorkspaceInfo::FromJson(*Info);
		}
	}
	if (!bConnected || FPlatformTime::Seconds() - LastRefresh < RefreshPeriodSec)
	{
		return;
	}
	LastRefresh = FPlatformTime::Seconds();
	Refresh = Async(EAsyncExecution::ThreadPool, [Call = AgentCall, Id = Workspace.Id]()
	{
		const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
		Params->SetStringField(TEXT("workspace_id"), Id);
		TSharedPtr<FJsonObject> Result;
		FAVCSError Error;
		Call(TEXT("workspace.info"), Params, Result, Error, nullptr);
		return Result;
	});
}

void FAVCSSourceControlProvider::ApplyEvents()
{
	if (!Listener.IsValid() || FPlatformTime::Seconds() - LastEvents < EventsPeriodSec)
	{
		return;
	}
	LastEvents = FPlatformTime::Seconds();
	const FAVCSEventListener::FChanges Changes = Listener->Take();
	if (Changes.Info.IsSet())
	{
		Workspace = Changes.Info.GetValue();
	}

	TArray<FString> Files;
	if (Changes.bAll)
	{
		StateCache.GetKeys(Files);
	}
	else
	{
		// Only what somebody has asked about; the set drops repeated paths.
		TSet<FString> Cached;
		for (const FString& Path : Changes.Paths)
		{
			if (StateCache.Contains(Path))
			{
				Cached.Add(Path);
			}
		}
		Files = Cached.Array();
	}
	for (int32 First = 0; First < Files.Num(); First += StatusBatch)
	{
		ISourceControlProvider::Execute(ISourceControlOperation::Create<FUpdateStatus>(),
			TArray<FString>(Files.GetData() + First, FMath::Min(StatusBatch, Files.Num() - First)), EConcurrency::Asynchronous);
	}
}

void FAVCSSourceControlProvider::Tick()
{
	RefreshWorkspace();
	ApplyEvents();

	// One at a time and out of the queue first: a delegate may execute an
	// operation and so come back here.
	for (;;)
	{
		const int32 Index = Commands.IndexOfByPredicate([](const FAVCSCommandRef& Command) { return Command->bExecuteProcessed.load(); });
		if (Index == INDEX_NONE)
		{
			break;
		}
		const FAVCSCommandRef Command = Commands[Index];
		Commands.RemoveAt(Index);
		Finish(Command);
	}
	RunDeferred();
}

TSharedRef<SWidget> FAVCSSourceControlProvider::MakeSettingsWidget() const
{
	return SNew(SAVCSSourceControlSettings, const_cast<FAVCSSourceControlProvider&>(*this));
}

#undef LOCTEXT_NAMESPACE
