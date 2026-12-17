// The provider of AVCS for the Revision Control of the editor (06 §3.4). It runs
// the workers that are registered; the operations without one fail.

#pragma once

#include "AVCSSourceControlCommand.h"
#include "ISourceControlProvider.h"

class FAVCSSourceControlProvider : public ISourceControlProvider
{
public:
	FAVCSSourceControlProvider();

	/** A factory of the workers of one operation. */
	void RegisterWorker(const FName& OperationName, const FGetAVCSWorker& Factory);
	/** Set by the worker of Connect. */
	void SetConnected(bool bInConnected);
	/** How ops.cancel reaches the agent; replaced by the tests. Runs on a background thread. */
	void SetCancelSender(TFunction<void(const FString& OpId)> InSender);

	virtual void Init(bool bForceConnection = true) override;
	virtual void Close() override;
	virtual const FName& GetName() const override;
	virtual FText GetStatusText() const override;
	virtual TMap<EStatus, FString> GetStatus() const override;
	virtual bool IsEnabled() const override;
	virtual bool IsAvailable() const override;
	virtual bool QueryStateBranchConfig(const FString& ConfigSrc, const FString& ConfigDest) override;
	virtual void RegisterStateBranches(const TArray<FString>& BranchNames, const FString& ContentRoot) override;
	virtual int32 GetStateBranchIndex(const FString& BranchName) const override;
	virtual bool GetStateBranchAtIndex(int32 BranchIndex, FString& OutBranchName) const override;
	virtual ECommandResult::Type GetState(const TArray<FString>& InFiles, TArray<FSourceControlStateRef>& OutState, EStateCacheUsage::Type InStateCacheUsage) override;
	virtual ECommandResult::Type GetState(const TArray<FSourceControlChangelistRef>& InChangelists, TArray<FSourceControlChangelistStateRef>& OutState, EStateCacheUsage::Type InStateCacheUsage) override;
	virtual TArray<FSourceControlStateRef> GetCachedStateByPredicate(TFunctionRef<bool(const FSourceControlStateRef&)> Predicate) const override;
	virtual FDelegateHandle RegisterSourceControlStateChanged_Handle(const FSourceControlStateChanged::FDelegate& SourceControlStateChanged) override;
	virtual void UnregisterSourceControlStateChanged_Handle(FDelegateHandle Handle) override;
	virtual ECommandResult::Type Execute(const FSourceControlOperationRef& InOperation, FSourceControlChangelistPtr InChangelist, const TArray<FString>& InFiles, EConcurrency::Type InConcurrency = EConcurrency::Synchronous, const FSourceControlOperationComplete& InOperationCompleteDelegate = FSourceControlOperationComplete()) override;
	virtual bool CanExecuteOperation(const FSourceControlOperationRef& InOperation) const override;
	virtual bool CanCancelOperation(const FSourceControlOperationRef& InOperation) const override;
	virtual void CancelOperation(const FSourceControlOperationRef& InOperation) override;
	virtual TArray<TSharedRef<class ISourceControlLabel>> GetLabels(const FString& InMatchingSpec) const override;
	virtual TArray<FSourceControlChangelistRef> GetChangelists(EStateCacheUsage::Type InStateCacheUsage) override;
	virtual bool UsesLocalReadOnlyState() const override;
	virtual bool UsesChangelists() const override;
	virtual bool UsesUncontrolledChangelists() const override;
	virtual bool UsesCheckout() const override;
	virtual bool UsesFileRevisions() const override;
	virtual bool UsesSnapshots() const override;
	virtual bool AllowsDiffAgainstDepot() const override;
	virtual TOptional<bool> IsAtLatestRevision() const override;
	virtual TOptional<int> GetNumLocalChanges() const override;
	virtual void Tick() override;
	virtual TSharedRef<class SWidget> MakeSettingsWidget() const override;

	// The base class has more overloads of these two.
	using ISourceControlProvider::Execute;
	using ISourceControlProvider::GetState;
	using ISourceControlProvider::Init;
	using ISourceControlProvider::RegisterStateBranches;

private:
	ECommandResult::Type Reject(const FSourceControlOperationRef& Operation,
		const FSourceControlOperationComplete& Delegate, const FText& Error) const;
	ECommandResult::Type WaitFor(const FAVCSCommandRef& Command);
	void Finish(const FAVCSCommandRef& Command);
	void Cancel(const FAVCSCommandRef& Command);

	/** Game thread only. */
	TArray<FAVCSCommandRef> Commands;
	TMap<FName, FGetAVCSWorker> Workers;
	TFunction<void(const FString&)> CancelSender;
	bool bConnected = false;
	FSourceControlStateChanged OnStateChanged;
};
