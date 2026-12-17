// A worker does one operation of revision control (06 §3.3).

#pragma once

#include "CoreMinimal.h"
#include "Templates/SharedPointer.h"

class FAVCSSourceControlCommand;

class IAVCSSourceControlWorker
{
public:
	virtual ~IAVCSSourceControlWorker() = default;

	/** The name of the operation (ISourceControlOperation::GetName). */
	virtual FName GetName() const = 0;

	/** On a background thread: only the agent and the reading of its answers. */
	virtual bool Execute(FAVCSSourceControlCommand& InCommand) = 0;

	/** On the game thread: puts the result into the cache; true when something changed. */
	virtual bool UpdateStates() const = 0;
};

using FAVCSWorkerRef = TSharedRef<IAVCSSourceControlWorker, ESPMode::ThreadSafe>;

DECLARE_DELEGATE_RetVal(FAVCSWorkerRef, FGetAVCSWorker);
