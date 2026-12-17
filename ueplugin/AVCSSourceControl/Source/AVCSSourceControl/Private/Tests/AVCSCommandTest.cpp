// Execution and cancelling of operations with workers that do nothing real.

#include "AVCSSourceControlProvider.h"
#include "HAL/Event.h"
#include "HAL/PlatformProcess.h"
#include "Misc/AutomationTest.h"
#include "Misc/Paths.h"
#include "SourceControlOperations.h"

#if WITH_DEV_AUTOMATION_TESTS

namespace
{
	/** What the fake workers of one test do and have done. */
	struct FFakeScript
	{
		FAVCSSourceControlProvider* Provider = nullptr;
		bool bSucceed = true;
		/** Wait until the test lets the worker go, or until it is cancelled. */
		bool bBlock = false;
		std::atomic<bool> bRelease{false};
		std::atomic<int32> Executed{0};
		std::atomic<bool> bExecutedOnGameThread{false};
		int32 Updated = 0;
		TArray<FString> Files;
		FString OpId;
	};

	class FFakeWorker : public IAVCSSourceControlWorker
	{
	public:
		FFakeWorker(FName InName, TSharedRef<FFakeScript> InScript)
			: Name(InName)
			, Script(InScript)
		{
		}

		virtual FName GetName() const override
		{
			return Name;
		}

		virtual bool Execute(FAVCSSourceControlCommand& Command) override
		{
			Script->bExecutedOnGameThread = IsInGameThread();
			Script->Files = Command.Files;
			Script->OpId = Command.OpId;
			++Script->Executed;
			// Bounded, so that a failure does not leave a thread of the pool busy.
			const double Deadline = FPlatformTime::Seconds() + 20.0;
			while (Script->bBlock && !Script->bRelease && !Command.bCancelled && FPlatformTime::Seconds() < Deadline)
			{
				FPlatformProcess::Sleep(0.005f);
			}
			if (!Script->bSucceed)
			{
				Command.ResultInfo.ErrorMessages.Add(FText::FromString(TEXT("fake failure")));
			}
			return Script->bSucceed && !Command.bCancelled;
		}

		virtual bool UpdateStates() const override
		{
			++Script->Updated;
			if (Name == TEXT("Connect") && Script->bSucceed)
			{
				Script->Provider->SetConnection(true, FAVCSWorkspaceInfo(), FString(), FText());
			}
			return true;
		}

	private:
		FName Name;
		TSharedRef<FFakeScript> Script;
	};

	TSharedRef<FFakeScript> Register(FAVCSSourceControlProvider& Provider, const TCHAR* Name)
	{
		const TSharedRef<FFakeScript> Script = MakeShared<FFakeScript>();
		Script->Provider = &Provider;
		const FName Operation(Name);
		Provider.RegisterWorker(Operation, FGetAVCSWorker::CreateLambda([Operation, Script]() -> FAVCSWorkerRef
		{
			return MakeShared<FFakeWorker, ESPMode::ThreadSafe>(Operation, Script);
		}));
		return Script;
	}

	/** Ticks the provider as the editor does until Done or 10 s. */
	bool TickUntil(FAVCSSourceControlProvider& Provider, TFunctionRef<bool()> Done)
	{
		const double Deadline = FPlatformTime::Seconds() + 10.0;
		while (!Done() && FPlatformTime::Seconds() < Deadline)
		{
			Provider.Tick();
			FPlatformProcess::Sleep(0.005f);
		}
		return Done();
	}
}

#define AVCS_TEST_FLAGS (EAutomationTestFlags::EditorContext | EAutomationTestFlags::EngineFilter)

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSCommandSyncTest, "AVCS.Command.Synchronous", AVCS_TEST_FLAGS)

bool FAVCSCommandSyncTest::RunTest(const FString& Parameters)
{
	AddExpectedError(TEXT("fake failure"), EAutomationExpectedErrorFlags::Contains, 0);
	AddExpectedError(TEXT("AVCS"), EAutomationExpectedErrorFlags::Contains, 0);

	FAVCSSourceControlProvider Provider;
	const TSharedRef<FFakeScript> Connect = Register(Provider, TEXT("Connect"));
	const TSharedRef<FFakeScript> Status = Register(Provider, TEXT("UpdateStatus"));
	int32 Changed = 0;
	Provider.RegisterSourceControlStateChanged_Handle(FSourceControlStateChanged::FDelegate::CreateLambda([&Changed]() { ++Changed; }));

	ECommandResult::Type Delegated = ECommandResult::Failed;
	const ECommandResult::Type Result = Provider.ISourceControlProvider::Execute(
		ISourceControlOperation::Create<FUpdateStatus>(), TArray<FString>{TEXT("../Content/A.uasset")}, EConcurrency::Synchronous,
		FSourceControlOperationComplete::CreateLambda([&Delegated](const FSourceControlOperationRef&, ECommandResult::Type In) { Delegated = In; }));

	TestEqual(TEXT("result"), Result, ECommandResult::Succeeded);
	TestEqual(TEXT("result of the delegate"), Delegated, ECommandResult::Succeeded);
	TestEqual(TEXT("connected first"), Connect->Executed.load(), 1);
	TestTrue(TEXT("available after Connect"), Provider.IsAvailable());
	TestFalse(TEXT("the worker is off the game thread"), Status->bExecutedOnGameThread.load());
	TestEqual(TEXT("states updated"), Status->Updated, 1);
	TestEqual(TEXT("change broadcasts"), Changed, 2);
	TestTrue(TEXT("the path is absolute and normalized"), Status->Files.Num() == 1
		&& !FPaths::IsRelative(Status->Files[0]) && !Status->Files[0].Contains(TEXT("\\")) && !Status->Files[0].Contains(TEXT("..")));

	Status->bSucceed = false;
	const FSourceControlOperationRef Failing = ISourceControlOperation::Create<FUpdateStatus>();
	TestEqual(TEXT("a failed worker"), Provider.ISourceControlProvider::Execute(Failing), ECommandResult::Failed);
	TestEqual(TEXT("its error is on the operation"), Failing->GetResultInfo().ErrorMessages.Num(), 1);
	TestEqual(TEXT("no second Connect"), Connect->Executed.load(), 1);

	TestEqual(TEXT("an operation without a worker"),
		Provider.ISourceControlProvider::Execute(ISourceControlOperation::Create<FSync>()), ECommandResult::Failed);
	Provider.Close();
	TestFalse(TEXT("not available after Close"), Provider.IsAvailable());

	Connect->bSucceed = false;
	const int32 Before = Status->Executed.load();
	TestEqual(TEXT("without a connection"),
		Provider.ISourceControlProvider::Execute(ISourceControlOperation::Create<FUpdateStatus>()), ECommandResult::Failed);
	TestEqual(TEXT("the operation is not run"), Status->Executed.load(), Before);
	return true;
}

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSCommandAsyncTest, "AVCS.Command.Asynchronous", AVCS_TEST_FLAGS)

bool FAVCSCommandAsyncTest::RunTest(const FString& Parameters)
{
	FAVCSSourceControlProvider Provider;
	Provider.SetConnection(true, FAVCSWorkspaceInfo(), FString(), FText());
	const TSharedRef<FFakeScript> Status = Register(Provider, TEXT("UpdateStatus"));
	Status->bBlock = true;

	int32 Done = 0;
	const ECommandResult::Type Result = Provider.ISourceControlProvider::Execute(
		ISourceControlOperation::Create<FUpdateStatus>(), EConcurrency::Asynchronous,
		FSourceControlOperationComplete::CreateLambda([&Done](const FSourceControlOperationRef&, ECommandResult::Type In)
		{
			Done += In == ECommandResult::Succeeded ? 1 : 100;
		}));
	TestEqual(TEXT("queued"), Result, ECommandResult::Succeeded);
	Provider.Tick();
	TestEqual(TEXT("not done while the worker runs"), Done, 0);

	Status->bRelease = true;
	TestTrue(TEXT("the delegate comes from Tick"), TickUntil(Provider, [&Done]() { return Done != 0; }));
	TestEqual(TEXT("once, with success"), Done, 1);
	Provider.Close();
	return true;
}

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSCommandCancelTest, "AVCS.Command.Cancel", AVCS_TEST_FLAGS)

bool FAVCSCommandCancelTest::RunTest(const FString& Parameters)
{
	FAVCSSourceControlProvider Provider;
	Provider.SetConnection(true, FAVCSWorkspaceInfo(), FString(), FText());
	const TSharedRef<FFakeScript> CheckIn = Register(Provider, TEXT("CheckIn"));
	const TSharedRef<FFakeScript> Sync = Register(Provider, TEXT("Sync"));
	const TSharedRef<FFakeScript> Status = Register(Provider, TEXT("UpdateStatus"));
	CheckIn->bBlock = true;
	Sync->bBlock = true;

	// The sender runs on a thread of the pool; its value is shared with it.
	struct FSent
	{
		FCriticalSection Lock;
		TArray<FString> OpIds;
		int32 Num() { const FScopeLock Guard(&Lock); return OpIds.Num(); }
	};
	const TSharedRef<FSent, ESPMode::ThreadSafe> Sent = MakeShared<FSent, ESPMode::ThreadSafe>();
	Provider.SetCancelSender([Sent](const FString& OpId)
	{
		const FScopeLock Guard(&Sent->Lock);
		Sent->OpIds.Add(OpId);
	});

	const FSourceControlOperationRef Commit = ISourceControlOperation::Create<FCheckIn>();
	TestTrue(TEXT("CheckIn can be cancelled"), Provider.CanCancelOperation(Commit));
	TestFalse(TEXT("UpdateStatus cannot"), Provider.CanCancelOperation(ISourceControlOperation::Create<FUpdateStatus>()));

	TOptional<ECommandResult::Type> Commited;
	Provider.ISourceControlProvider::Execute(Commit, EConcurrency::Asynchronous,
		FSourceControlOperationComplete::CreateLambda([&Commited](const FSourceControlOperationRef&, ECommandResult::Type In) { Commited = In; }));
	TestTrue(TEXT("started"), TickUntil(Provider, [&CheckIn]() { return CheckIn->Executed.load() == 1; }));
	Provider.CancelOperation(Commit);
	TestTrue(TEXT("finished"), TickUntil(Provider, [&Commited, &Sent]() { return Commited.IsSet() && Sent->Num() == 1; }));
	TestTrue(TEXT("as cancelled"), Commited.IsSet() && Commited.GetValue() == ECommandResult::Cancelled);
	TestTrue(TEXT("ops.cancel has the op_id"), Sent->Num() == 1 && Sent->OpIds[0] == CheckIn->OpId);

	// A synchronous operation is cancelled while the editor waits for it: here
	// by the delegate of another operation that finishes meanwhile.
	const FSourceControlOperationRef Get = ISourceControlOperation::Create<FSync>();
	Status->bBlock = true;
	Provider.ISourceControlProvider::Execute(ISourceControlOperation::Create<FUpdateStatus>(), EConcurrency::Asynchronous,
		FSourceControlOperationComplete::CreateLambda([&Provider, &Get](const FSourceControlOperationRef&, ECommandResult::Type)
		{
			Provider.CancelOperation(Get);
		}));
	Status->bRelease = true;
	TestEqual(TEXT("a synchronous Sync"), Provider.ISourceControlProvider::Execute(Get), ECommandResult::Cancelled);

	// Close stops what still runs.
	CheckIn->Executed = 0;
	Provider.ISourceControlProvider::Execute(ISourceControlOperation::Create<FCheckIn>(), EConcurrency::Asynchronous);
	TestTrue(TEXT("running"), TickUntil(Provider, [&CheckIn]() { return CheckIn->Executed.load() == 1; }));
	const double Start = FPlatformTime::Seconds();
	Provider.Close();
	TestTrue(TEXT("Close does not hang"), FPlatformTime::Seconds() - Start < 5.0);
	return true;
}

#endif
