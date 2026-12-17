#include "AVCSSourceControlState.h"

#include "Misc/Paths.h"
#include "RevisionControlStyle/RevisionControlStyle.h"
#include "Textures/SlateIcon.h"

#define LOCTEXT_NAMESPACE "AVCSSourceControl"

FAVCSFileStatus FAVCSFileStatus::FromJson(const FJsonObject& Json)
{
	FAVCSFileStatus Status;
	Json.TryGetStringField(TEXT("abs_path"), Status.File);
	FPaths::NormalizeFilename(Status.File);
	Json.TryGetStringField(TEXT("local"), Status.Local);
	Json.TryGetStringField(TEXT("remote"), Status.Remote);
	Json.TryGetBoolField(TEXT("tracked"), Status.bTracked);
	Json.TryGetBoolField(TEXT("lockable"), Status.bLockable);
	Json.TryGetNumberField(TEXT("have_commit"), Status.HaveCommit);
	Json.TryGetNumberField(TEXT("head_commit"), Status.HeadCommit);
	const TSharedPtr<FJsonObject>* Object = nullptr;
	if (Json.TryGetObjectField(TEXT("lock"), Object))
	{
		Status.bLocked = true;
		(*Object)->TryGetBoolField(TEXT("is_mine"), Status.bLockedByMe);
		(*Object)->TryGetStringField(TEXT("owner_name"), Status.LockOwner);
		(*Object)->TryGetStringField(TEXT("host_name"), Status.LockHost);
	}
	if (Json.TryGetObjectField(TEXT("conflict"), Object))
	{
		(*Object)->TryGetNumberField(TEXT("server_commit"), Status.ConflictCommit);
	}
	return Status;
}

FAVCSSourceControlState::FAVCSSourceControlState(const FString& File)
{
	Status.File = File;
}

int32 FAVCSSourceControlState::GetHistorySize() const
{
	return History.Num();
}

TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> FAVCSSourceControlState::GetHistoryItem(int32 HistoryIndex) const
{
	if (!History.IsValidIndex(HistoryIndex))
	{
		return nullptr;
	}
	return History[HistoryIndex];
}

TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> FAVCSSourceControlState::FindHistoryRevision(int32 RevisionNumber) const
{
	for (const auto& Revision : History)
	{
		if (Revision->GetRevisionNumber() == RevisionNumber)
		{
			return Revision;
		}
	}
	return nullptr;
}

TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> FAVCSSourceControlState::FindHistoryRevision(const FString& InRevision) const
{
	for (const auto& Revision : History)
	{
		if (Revision->GetRevision() == InRevision)
		{
			return Revision;
		}
	}
	return nullptr;
}

TSharedPtr<ISourceControlRevision, ESPMode::ThreadSafe> FAVCSSourceControlState::GetCurrentRevision() const
{
	return FindHistoryRevision(static_cast<int32>(Status.HaveCommit));
}

ISourceControlState::FResolveInfo FAVCSSourceControlState::GetResolveInfo() const
{
	FResolveInfo Info;
	if (IsConflicted())
	{
		Info.BaseFile = Status.File;
		Info.RemoteFile = Status.File;
		Info.BaseRevision = FString::Printf(TEXT("#%lld"), Status.HaveCommit);
		Info.RemoteRevision = FString::Printf(TEXT("#%lld"), Status.ConflictCommit);
	}
	return Info;
}

bool FAVCSSourceControlState::IsOutdated() const
{
	return Status.Remote == TEXT("outdated") || Status.Remote == TEXT("deleted_on_server");
}

bool FAVCSSourceControlState::IsLockedByOther() const
{
	return Status.bLocked && !Status.bLockedByMe;
}

FAVCSSourceControlState::EKind FAVCSSourceControlState::Kind() const
{
	if (IsConflicted())
	{
		return EKind::Conflicted;
	}
	if (IsLockedByOther())
	{
		return EKind::LockedByOther;
	}
	if (IsOutdated())
	{
		return EKind::Outdated;
	}
	if (Status.bLocked)
	{
		return EKind::LockedByMe;
	}
	if (IsAdded())
	{
		return EKind::Added;
	}
	if (IsDeleted())
	{
		return EKind::Deleted;
	}
	return Status.Local == TEXT("modified") ? EKind::Modified : EKind::None;
}

FName FAVCSSourceControlState::IconName() const
{
	switch (Kind())
	{
	case EKind::Conflicted: return TEXT("RevisionControl.Conflicted");
	case EKind::LockedByOther: return TEXT("RevisionControl.CheckedOutByOtherUser");
	case EKind::Outdated: return TEXT("RevisionControl.NotAtHeadRevision");
	case EKind::LockedByMe: return TEXT("RevisionControl.CheckedOut");
	case EKind::Added: return TEXT("RevisionControl.OpenForAdd");
	case EKind::Deleted: return TEXT("RevisionControl.MarkedForDelete");
	case EKind::Modified: return TEXT("RevisionControl.ModifiedLocally");
	default: return NAME_None;
	}
}

FSlateIcon FAVCSSourceControlState::GetIcon() const
{
	const FName Name = IconName();
	return Name.IsNone() ? FSlateIcon() : FSlateIcon(FRevisionControlStyleManager::GetStyleSetName(), Name);
}

FText FAVCSSourceControlState::GetDisplayName() const
{
	switch (Kind())
	{
	case EKind::Conflicted: return LOCTEXT("Conflicted", "Конфликт");
	case EKind::LockedByOther: return LOCTEXT("StateLockedByOther", "Заблокирован другим пользователем");
	case EKind::Outdated: return LOCTEXT("StateOutdated", "Не последняя версия");
	case EKind::LockedByMe: return LOCTEXT("StateLockedByMe", "Заблокирован вами");
	case EKind::Added: return LOCTEXT("StateAdded", "Новый");
	case EKind::Deleted: return LOCTEXT("StateDeleted", "Удалён");
	case EKind::Modified: return LOCTEXT("StateModified", "Изменён");
	default: return FText::GetEmpty();
	}
}

FText FAVCSSourceControlState::GetDisplayTooltip() const
{
	const TOptional<FText> Warning = GetWarningText();
	return Warning.IsSet() ? Warning.GetValue() : GetDisplayName();
}

TOptional<FText> FAVCSSourceControlState::GetWarningText() const
{
	if (IsLockedByOther())
	{
		return FText::Format(LOCTEXT("WarningLocked", "Заблокирован: {0} ({1})"),
			FText::FromString(Status.LockOwner), FText::FromString(Status.LockHost));
	}
	if (IsOutdated())
	{
		return FText::Format(LOCTEXT("WarningOutdated", "Не последняя версия: у вас #{0}, на сервере #{1}"),
			FText::AsNumber(Status.HaveCommit, &FNumberFormattingOptions::DefaultNoGrouping()),
			FText::AsNumber(Status.HeadCommit, &FNumberFormattingOptions::DefaultNoGrouping()));
	}
	return TOptional<FText>();
}

TOptional<FText> FAVCSSourceControlState::GetStatusText() const
{
	const TOptional<FText> Warning = GetWarningText();
	if (Warning.IsSet())
	{
		return Warning;
	}
	const FText Name = GetDisplayName();
	return Name.IsEmpty() ? TOptional<FText>() : TOptional<FText>(Name);
}

const FString& FAVCSSourceControlState::GetFilename() const
{
	return Status.File;
}

const FDateTime& FAVCSSourceControlState::GetTimeStamp() const
{
	return TimeStamp;
}

bool FAVCSSourceControlState::IsCurrent() const
{
	return Status.Remote == TEXT("current") || Status.Remote == TEXT("none");
}

bool FAVCSSourceControlState::IsSourceControlled() const
{
	return Status.bTracked || IsAdded();
}

bool FAVCSSourceControlState::IsLocal() const
{
	return !Status.bTracked;
}

bool FAVCSSourceControlState::IsAdded() const
{
	return Status.Local == TEXT("added");
}

bool FAVCSSourceControlState::IsDeleted() const
{
	return Status.Local == TEXT("deleted");
}

bool FAVCSSourceControlState::IsIgnored() const
{
	return Status.Local == TEXT("ignored") || Status.Local == TEXT("excluded");
}

bool FAVCSSourceControlState::IsConflicted() const
{
	return Status.Local == TEXT("conflicted");
}

bool FAVCSSourceControlState::IsModified() const
{
	return Status.Local == TEXT("modified") || IsAdded() || IsDeleted() || IsConflicted();
}

bool FAVCSSourceControlState::IsCheckedOut() const
{
	return Status.bLockable ? Status.bLocked && Status.bLockedByMe : Status.Local == TEXT("modified");
}

bool FAVCSSourceControlState::IsCheckedOutOther(FString* Who) const
{
	if (!IsLockedByOther())
	{
		return false;
	}
	if (Who != nullptr)
	{
		*Who = FString::Printf(TEXT("%s (%s)"), *Status.LockOwner, *Status.LockHost);
	}
	return true;
}

bool FAVCSSourceControlState::CanCheckout() const
{
	return Status.bLockable && Status.bTracked && !Status.bLocked && Status.Remote == TEXT("current") && !IsDeleted();
}

bool FAVCSSourceControlState::CanCheckIn() const
{
	return (Status.Local == TEXT("modified") || IsAdded() || IsDeleted()) && IsCurrent() && !IsLockedByOther();
}

bool FAVCSSourceControlState::CanEdit() const
{
	return !Status.bLockable || !bEnforceReadonly || (Status.bLocked && Status.bLockedByMe)
		|| IsAdded() || Status.Local == TEXT("modified");
}

bool FAVCSSourceControlState::CanAdd() const
{
	return Status.Local == TEXT("excluded");
}

bool FAVCSSourceControlState::CanDelete() const
{
	// The editor deletes nothing that is source controlled and cannot be deleted,
	// so a new file can be (M12).
	return IsSourceControlled() && !IsDeleted() && !IsLockedByOther();
}

bool FAVCSSourceControlState::CanRevert() const
{
	return IsModified() || (Status.bLocked && Status.bLockedByMe);
}

bool FAVCSSourceControlState::IsUnknown() const
{
	return Status.Local.IsEmpty() || (Status.Remote == TEXT("unknown") && !Status.bTracked);
}

#undef LOCTEXT_NAMESPACE
