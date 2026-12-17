#include "AVCSEventListener.h"

#include "Dom/JsonValue.h"
#include "HAL/Event.h"
#include "HAL/PlatformProcess.h"
#include "HAL/RunnableThread.h"
#include "Misc/Paths.h"

FAVCSEventListener::FAVCSEventListener(FAVCSAgentEnvironment InEnvironment, const FAVCSWorkspaceInfo& Workspace, float InReconnectSec)
	: Environment(MoveTemp(InEnvironment))
	, WorkspaceId(Workspace.Id)
	, RootPath(Workspace.RootPath)
	, ReconnectSec(InReconnectSec)
	, Wake(FPlatformProcess::GetSynchEventFromPool(true))
{
	Thread = FRunnableThread::Create(this, TEXT("AVCSEventListener"), 0, TPri_BelowNormal);
}

FAVCSEventListener::~FAVCSEventListener()
{
	if (Thread != nullptr)
	{
		// Kill calls Stop and waits.
		Thread->Kill(true);
		delete Thread;
	}
	FPlatformProcess::ReturnSynchEventToPool(Wake);
}

FAVCSEventListener::FChanges FAVCSEventListener::Take()
{
	FChanges Changes;
	// The flag first: paths that come after it are taken with the next call.
	Changes.bAll = bAll.exchange(false);
	FString Path;
	while (Paths.Dequeue(Path))
	{
		Changes.Paths.Add(MoveTemp(Path));
	}
	const FScopeLock Guard(&InfoLock);
	Changes.Info = MoveTemp(Info);
	Info.Reset();
	return Changes;
}

uint32 FAVCSEventListener::Run()
{
	const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
	Params->SetArrayField(TEXT("workspace_ids"), {MakeShared<FJsonValueString>(WorkspaceId)});
	const FAVCSAgentClient Client(Environment);
	while (!bStop)
	{
		Client.Listen(Params, bStop,
			// What happened while nobody listened is not known.
			[this]() { bAll = true; },
			[this](const FString& Event, const TSharedPtr<FJsonObject>& Data) { Handle(Event, *Data); });
		Wake->Wait(FTimespan::FromSeconds(ReconnectSec));
	}
	return 0;
}

void FAVCSEventListener::Stop()
{
	bStop = true;
	Wake->Trigger();
}

void FAVCSEventListener::Handle(const FString& Event, const FJsonObject& Data)
{
	if (Event == TEXT("workspace_info"))
	{
		const FAVCSWorkspaceInfo Read = FAVCSWorkspaceInfo::FromJson(Data);
		if (Read.Id == WorkspaceId)
		{
			const FScopeLock Guard(&InfoLock);
			Info = Read;
		}
		return;
	}
	FString Id;
	if (Event != TEXT("workspace_changed") || !Data.TryGetStringField(TEXT("workspace_id"), Id) || Id != WorkspaceId)
	{
		return;
	}
	const TArray<TSharedPtr<FJsonValue>>* Changed = nullptr;
	if (!Data.TryGetArrayField(TEXT("paths"), Changed))
	{
		// "paths": null is everything.
		bAll = true;
		return;
	}
	for (const TSharedPtr<FJsonValue>& Value : *Changed)
	{
		// The agent names the files as the repository does.
		Paths.Enqueue(RootPath / Value->AsString());
	}
}
