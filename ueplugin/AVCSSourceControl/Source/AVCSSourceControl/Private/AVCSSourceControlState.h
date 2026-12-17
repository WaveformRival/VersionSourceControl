// The state of one file for the editor (06 §6). Game thread only.

#pragma once

#include "AVCSSourceControlRevision.h"
#include "ISourceControlState.h"

/** FileStatus of the agent (04 §5.3). */
struct FAVCSFileStatus
{
	/** Absolute, with forward slashes. */
	FString File;
	/** Empty until a status has come. */
	FString Local;
	FString Remote = TEXT("unknown");
	bool bTracked = false;
	bool bLockable = false;
	bool bLocked = false;
	bool bLockedByMe = false;
	FString LockOwner;
	FString LockHost;
	int64 HaveCommit = 0;
	int64 HeadCommit = 0;
	/** The version on the server that conflicts, 0 when it is deleted there. */
	int64 ConflictCommit = 0;

	static FAVCSFileStatus FromJson(const FJsonObject& Json);
};

class FAVCSSourceControlState : public ISourceControlState
{
public:
	explicit FAVCSSourceControlState(const FString& File);

	FAVCSFileStatus Status;
	/** Newest first. */
	FAVCSHistory History;
	FDateTime TimeStamp = FDateTime(0);
	bool bEnforceReadonly = false;

	virtual int32 GetHistorySize() const override;
	virtual TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> GetHistoryItem(int32 HistoryIndex) const override;
	virtual TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> FindHistoryRevision(int32 RevisionNumber) const override;
	virtual TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> FindHistoryRevision(const FString& InRevision) const override;
	virtual TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> GetCurrentRevision() const override;
	virtual FResolveInfo GetResolveInfo() const override;
	virtual FSlateIcon GetIcon() const override;
	virtual FText GetDisplayName() const override;
	virtual FText GetDisplayTooltip() const override;
	virtual TOptional<FText> GetWarningText() const override;
	virtual TOptional<FText> GetStatusText() const override;
	virtual const FString& GetFilename() const override;
	virtual const FDateTime& GetTimeStamp() const override;
	virtual bool CanCheckIn() const override;
	virtual bool CanCheckout() const override;
	virtual bool IsCheckedOut() const override;
	virtual bool IsCheckedOutOther(FString* Who = nullptr) const override;
	virtual bool IsCheckedOutInOtherBranch(const FString& CurrentBranch = FString()) const override { return false; }
	virtual bool IsModifiedInOtherBranch(const FString& CurrentBranch = FString()) const override { return false; }
	virtual bool IsCheckedOutOrModifiedInOtherBranch(const FString& CurrentBranch = FString()) const override { return false; }
	virtual TArray<FString> GetCheckedOutBranches() const override { return {}; }
	virtual FString GetOtherUserBranchCheckedOuts() const override { return FString(); }
	virtual bool GetOtherBranchHeadModification(FString& HeadBranchOut, FString& ActionOut, int32& HeadChangeListOut) const override { return false; }
	virtual bool IsCurrent() const override;
	virtual bool IsSourceControlled() const override;
	virtual bool IsLocal() const override;
	virtual bool IsAdded() const override;
	virtual bool IsDeleted() const override;
	virtual bool IsIgnored() const override;
	virtual bool CanEdit() const override;
	virtual bool CanDelete() const override;
	virtual bool IsUnknown() const override;
	virtual bool IsModified() const override;
	virtual bool CanAdd() const override;
	virtual bool IsConflicted() const override;
	virtual bool CanRevert() const override;

private:
	/** What is shown of the file, in the order of the priority of 06 §6. */
	enum class EKind : uint8 { None, Conflicted, LockedByOther, Outdated, LockedByMe, Added, Deleted, Modified };
	EKind Kind() const;
	/** A brush of the style of revision control, none for an ordinary file. */
	FName IconName() const;
	bool IsOutdated() const;
	bool IsLockedByOther() const;
};

using FAVCSStateRef = TSharedRef<FAVCSSourceControlState, ESPMode::ThreadSafe>;
