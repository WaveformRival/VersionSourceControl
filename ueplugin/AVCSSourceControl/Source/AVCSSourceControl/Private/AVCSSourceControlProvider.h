// The provider of AVCS for the Revision Control of the editor (06 §3.4). It runs
// the workers that are registered; the operations without one fail.

#pragma once

#include "Runtime/Launch/Resources/Version.h"
#include "AVCSEventListener.h"
#include "AVCSSourceControlCommand.h"
#include "AVCSSourceControlState.h"
#include "Async/Future.h"
#include "ISourceControlProvider.h"

class FAVCSSourceControlProvider : public ISourceControlProvider
{
public:
	FAVCSSourceControlProvider();

	/** A factory of the workers of one operation. */
	void RegisterWorker(const FName& OperationName, const FGetAVCSWorker& Factory);
	/** Set by the worker of Connect. */
	void SetConnection(bool bInConnected, const FAVCSWorkspaceInfo& Info, const FString& InAgentVersion, const FText& Error);
	/** Follows the events of the connected copy (06 §8); again for the same copy does nothing. */
	void StartListening(const FAVCSAgentEnvironment& Environment = FAVCSAgentEnvironment::FromSystem());
	const FAVCSWorkspaceInfo& GetWorkspace() const { return Workspace; }
	const FString& GetPluginVersion() const { return PluginVersion; }
	/** How the workers call the agent; replaced by the tests. */
	void SetAgentCall(FAVCSCall InCall) { AgentCall = MoveTemp(InCall); }
	const FAVCSCall& GetAgentCall() const { return AgentCall; }
	/** The state of the cache, made unknown when there is none. File is absolute and normalized. */
	FAVCSStateRef GetStateInternal(const FString& File);
	/** How ops.cancel reaches the agent; replaced by the tests. Runs on a background thread. */
	void SetCancelSender(TFunction<void(const FString& OpId)> InSender);
	/** The pause after a failed Connect before the next one in the background; the tests shorten it. */
	void SetConnectRetryPeriod(double Seconds) { ConnectRetrySec = Seconds; }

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
#if ENGINE_MINOR_VERSION >= 7
	virtual bool GetStateBranchAtIndex(int32 BranchIndex, FString& OutBranchName) const override;
#endif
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
	/** An operation that waits for the Connect in the background. */
	struct FDeferred
	{
		FSourceControlOperationRef Operation;
		TArray<FString> Files;
		FSourceControlOperationComplete Delegate;
	};

	ECommandResult::Type Reject(const FSourceControlOperationRef& Operation,
		const FSourceControlOperationComplete& Delegate, const FText& Error, bool bLog = true) const;
	/** With bLeaveOnCancel the user may stop waiting, and the command goes on in the background. */
	ECommandResult::Type WaitFor(const FAVCSCommandRef& Command, bool bLeaveOnCancel = false);
	/** The Connect that runs, or a new one in the background; null in the pause after a failure (06 §3.4). */
	FAVCSCommandPtr ConnectInBackground();
	bool IsConnecting() const;
	/** Once no Connect runs, the deferred operations run or fail. */
	void RunDeferred();
	FText ConnectionError() const;
	void Finish(const FAVCSCommandRef& Command);
	void Cancel(const FAVCSCommandRef& Command);

	void RefreshWorkspace();
	/** Once a second: what the listener has got becomes UpdateStatus of the cached files. */
	void ApplyEvents();

	FAVCSWorkspaceInfo Workspace;
	FString AgentVersion;
	FString PluginVersion;
	FText LastError;
	/** Keys are absolute paths; FString compares them without regard to case. */
	TMap<FString, FAVCSStateRef> StateCache;
	TUniquePtr<FAVCSEventListener> Listener;
	double LastEvents = 0.0;
	TFuture<TSharedPtr<FJsonObject>> Refresh;
	double LastRefresh = 0.0;
	/** Game thread only. */
	TArray<FAVCSCommandRef> Commands;
	TMap<FName, FGetAVCSWorker> Workers;
	TFunction<void(const FString&)> CancelSender;
	FAVCSCall AgentCall;
	bool bConnected = false;
	/** Game thread only. */
	TArray<FDeferred> Deferred;
	/** No Connect in the background before this time. */
	double NextConnect = 0.0;
	double ConnectRetrySec = 30.0;
	FSourceControlStateChanged OnStateChanged;
};
