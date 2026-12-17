#include "AVCSSourceControlRevision.h"

#include "HAL/FileManager.h"
#include "Misc/Paths.h"

TSharedRef<FAVCSSourceControlRevision, ESPMode::ThreadSafe> FAVCSSourceControlRevision::FromJson(const FJsonObject& Json,
	const FString& File, const FString& InWorkspaceId, const FAVCSCall& InCall)
{
	TSharedRef<FAVCSSourceControlRevision, ESPMode::ThreadSafe> Result = MakeShared<FAVCSSourceControlRevision, ESPMode::ThreadSafe>();
	Result->Filename = File;
	Result->WorkspaceId = InWorkspaceId;
	Result->Call = InCall;
	Json.TryGetNumberField(TEXT("commit_id"), Result->CommitId);
	Result->Revision = FString::Printf(TEXT("#%d"), Result->CommitId);
	Json.TryGetStringField(TEXT("message"), Result->Description);
	Json.TryGetStringField(TEXT("author_name"), Result->UserName);
	FString Action;
	Json.TryGetStringField(TEXT("action"), Action);
	FString MovedFrom;
	if (Json.TryGetStringField(TEXT("moved_from"), MovedFrom) && !MovedFrom.IsEmpty())
	{
		Result->Action = TEXT("branch");
	}
	else
	{
		Result->Action = Action == TEXT("modify") ? FString(TEXT("edit")) : Action;
	}
	FString Created;
	if (Json.TryGetStringField(TEXT("created_at"), Created))
	{
		FDateTime::ParseIso8601(*Created, Result->Date);
	}
	int64 Size = 0;
	Json.TryGetNumberField(TEXT("size"), Size);
	Result->Size = static_cast<int32>(FMath::Min<int64>(Size, MAX_int32));
	return Result;
}

bool FAVCSSourceControlRevision::Get(FString& InOutFilename, EConcurrency::Type InConcurrency) const
{
	// Synchronous in both cases, as in the provider of Perforce (06 §7.1).
	if (InOutFilename.IsEmpty())
	{
		InOutFilename = FPaths::ConvertRelativePathToFull(FPaths::DiffDir())
			/ FString::Printf(TEXT("TempFile-%d-%s"), CommitId, *FPaths::GetCleanFilename(Filename));
	}
	if (IFileManager::Get().FileExists(*InOutFilename))
	{
		return true;
	}
	const TSharedRef<FJsonObject> Params = MakeShared<FJsonObject>();
	Params->SetStringField(TEXT("workspace_id"), WorkspaceId);
	Params->SetStringField(TEXT("path"), Filename);
	Params->SetNumberField(TEXT("commit_id"), CommitId);
	Params->SetStringField(TEXT("dest_path"), FPaths::ConvertRelativePathToFull(InOutFilename));
	TSharedPtr<FJsonObject> Result;
	FAVCSError Error;
	return Call(TEXT("files.export_revision"), Params, Result, Error, nullptr);
}
