// One version of a file in its history (06 §7.1).

#pragma once

#include "AVCSTypes.h"
#include "ISourceControlRevision.h"

class FAVCSSourceControlRevision : public ISourceControlRevision
{
public:
	/** Json is a Revision of the agent; File is the absolute path. */
	static TSharedRef<FAVCSSourceControlRevision, ESPMode::ThreadSafe> FromJson(const FJsonObject& Json,
		const FString& File, const FString& WorkspaceId, const FAVCSCall& Call);

	/** Downloads the version, to a file of Saved/Diff when InOutFilename is empty. */
	virtual bool Get(FString& InOutFilename, EConcurrency::Type InConcurrency = EConcurrency::Synchronous) const override;
	virtual bool GetAnnotated(TArray<FAnnotationLine>& OutLines) const override { return false; }
	virtual bool GetAnnotated(FString& InOutFilename) const override { return false; }
	virtual const FString& GetFilename() const override { return Filename; }
	virtual int32 GetRevisionNumber() const override { return CommitId; }
	virtual const FString& GetRevision() const override { return Revision; }
	virtual const FString& GetDescription() const override { return Description; }
	virtual const FString& GetUserName() const override { return UserName; }
	virtual const FString& GetClientSpec() const override { return ClientSpec; }
	virtual const FString& GetAction() const override { return Action; }
	virtual TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> GetBranchSource() const override { return nullptr; }
	virtual const FDateTime& GetDate() const override { return Date; }
	virtual int32 GetCheckInIdentifier() const override { return CommitId; }
	virtual int32 GetFileSize() const override { return Size; }

private:
	FString Filename;
	FString Revision;
	FString Description;
	FString UserName;
	FString ClientSpec;
	FString Action;
	FString WorkspaceId;
	FDateTime Date = FDateTime(0);
	int32 CommitId = 0;
	int32 Size = 0;
	FAVCSCall Call;
};

using FAVCSHistory = TArray<TSharedRef<FAVCSSourceControlRevision, ESPMode::ThreadSafe>>;
