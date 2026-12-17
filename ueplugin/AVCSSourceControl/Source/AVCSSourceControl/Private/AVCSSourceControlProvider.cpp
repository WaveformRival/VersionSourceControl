#include "AVCSSourceControlProvider.h"

#include "ISourceControlLabel.h"
#include "SAVCSSourceControlSettings.h"

#define LOCTEXT_NAMESPACE "AVCSSourceControl"

void FAVCSSourceControlProvider::Init(bool bForceConnection)
{
}

void FAVCSSourceControlProvider::Close()
{
}

const FName& FAVCSSourceControlProvider::GetName() const
{
	static const FName Name(TEXT("AVCS"));
	return Name;
}

FText FAVCSSourceControlProvider::GetStatusText() const
{
	return LOCTEXT("StatusNotConnected", "AVCS: не подключено");
}

TMap<ISourceControlProvider::EStatus, FString> FAVCSSourceControlProvider::GetStatus() const
{
	TMap<EStatus, FString> Status;
	Status.Add(EStatus::Enabled, TEXT("No"));
	Status.Add(EStatus::Connected, TEXT("No"));
	return Status;
}

bool FAVCSSourceControlProvider::IsEnabled() const
{
	return false;
}

bool FAVCSSourceControlProvider::IsAvailable() const
{
	return false;
}

bool FAVCSSourceControlProvider::QueryStateBranchConfig(const FString& ConfigSrc, const FString& ConfigDest)
{
	return false;
}

void FAVCSSourceControlProvider::RegisterStateBranches(const TArray<FString>& BranchNames, const FString& ContentRoot)
{
}

int32 FAVCSSourceControlProvider::GetStateBranchIndex(const FString& BranchName) const
{
	return INDEX_NONE;
}

bool FAVCSSourceControlProvider::GetStateBranchAtIndex(int32 BranchIndex, FString& OutBranchName) const
{
	return false;
}

ECommandResult::Type FAVCSSourceControlProvider::GetState(const TArray<FString>& InFiles, TArray<FSourceControlStateRef>& OutState, EStateCacheUsage::Type InStateCacheUsage)
{
	return ECommandResult::Failed;
}

ECommandResult::Type FAVCSSourceControlProvider::GetState(const TArray<FSourceControlChangelistRef>& InChangelists, TArray<FSourceControlChangelistStateRef>& OutState, EStateCacheUsage::Type InStateCacheUsage)
{
	return ECommandResult::Failed;
}

TArray<FSourceControlStateRef> FAVCSSourceControlProvider::GetCachedStateByPredicate(TFunctionRef<bool(const FSourceControlStateRef&)> Predicate) const
{
	return {};
}

FDelegateHandle FAVCSSourceControlProvider::RegisterSourceControlStateChanged_Handle(const FSourceControlStateChanged::FDelegate& SourceControlStateChanged)
{
	return OnStateChanged.Add(SourceControlStateChanged);
}

void FAVCSSourceControlProvider::UnregisterSourceControlStateChanged_Handle(FDelegateHandle Handle)
{
	OnStateChanged.Remove(Handle);
}

ECommandResult::Type FAVCSSourceControlProvider::Execute(const FSourceControlOperationRef& InOperation, FSourceControlChangelistPtr InChangelist, const TArray<FString>& InFiles, EConcurrency::Type InConcurrency, const FSourceControlOperationComplete& InOperationCompleteDelegate)
{
	// The caller of an operation waits for the delegate even when it fails.
	InOperationCompleteDelegate.ExecuteIfBound(InOperation, ECommandResult::Failed);
	return ECommandResult::Failed;
}

bool FAVCSSourceControlProvider::CanExecuteOperation(const FSourceControlOperationRef& InOperation) const
{
	return false;
}

bool FAVCSSourceControlProvider::CanCancelOperation(const FSourceControlOperationRef& InOperation) const
{
	return false;
}

void FAVCSSourceControlProvider::CancelOperation(const FSourceControlOperationRef& InOperation)
{
}

TArray<TSharedRef<ISourceControlLabel>> FAVCSSourceControlProvider::GetLabels(const FString& InMatchingSpec) const
{
	return {};
}

TArray<FSourceControlChangelistRef> FAVCSSourceControlProvider::GetChangelists(EStateCacheUsage::Type InStateCacheUsage)
{
	return {};
}

bool FAVCSSourceControlProvider::UsesLocalReadOnlyState() const
{
	// Follows enforce_readonly of the working copy once there is one.
	return false;
}

bool FAVCSSourceControlProvider::UsesChangelists() const
{
	return false;
}

bool FAVCSSourceControlProvider::UsesUncontrolledChangelists() const
{
	return false;
}

bool FAVCSSourceControlProvider::UsesCheckout() const
{
	return true;
}

bool FAVCSSourceControlProvider::UsesFileRevisions() const
{
	return true;
}

bool FAVCSSourceControlProvider::UsesSnapshots() const
{
	return false;
}

bool FAVCSSourceControlProvider::AllowsDiffAgainstDepot() const
{
	return true;
}

TOptional<bool> FAVCSSourceControlProvider::IsAtLatestRevision() const
{
	return TOptional<bool>();
}

TOptional<int> FAVCSSourceControlProvider::GetNumLocalChanges() const
{
	return TOptional<int>();
}

void FAVCSSourceControlProvider::Tick()
{
}

TSharedRef<SWidget> FAVCSSourceControlProvider::MakeSettingsWidget() const
{
	return SNew(SAVCSSourceControlSettings);
}

#undef LOCTEXT_NAMESPACE
