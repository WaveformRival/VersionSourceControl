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
