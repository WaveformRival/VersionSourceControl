// The types of the answers of the agent (06 §2).

#pragma once

#include "CoreMinimal.h"
#include "Dom/JsonObject.h"

/** An error of a call: of the agent (04 §13), or of the way to it. */
struct FAVCSError
{
	FString Code;
	FString Message;
	TSharedPtr<FJsonObject> Details;
};

namespace AVCSErrorCode
{
	inline const TCHAR* AgentUnavailable = TEXT("AGENT_UNAVAILABLE");
	inline const TCHAR* Cancelled = TEXT("CANCELLED");
}

/** One call of the agent, blocking. Copied into the workers; the tests give their own. */
using FAVCSCall = TFunction<bool(const FString& Method, const TSharedRef<FJsonObject>& Params,
	TSharedPtr<FJsonObject>& OutResult, FAVCSError& OutError,
	TFunction<void(const TSharedPtr<FJsonObject>&)> OnProgress)>;

/** The text of an error for the user (06 §11). */
FText AVCSErrorText(const FAVCSError& Error);

/** WorkspaceInfo of the agent. */
struct FAVCSWorkspaceInfo
{
	FString Id;
	FString RootPath;
	FString ServerUrl;
	FString Repo;
	FString Branch;
	FString UserLogin;
	FString Connection;
	int32 IncomingCount = 0;
	int32 ChangeCount = 0;
	bool bEnforceReadonly = false;

	static FAVCSWorkspaceInfo FromJson(const FJsonObject& Json);
};
