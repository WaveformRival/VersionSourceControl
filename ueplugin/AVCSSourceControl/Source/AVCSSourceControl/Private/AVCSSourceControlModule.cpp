#include "AVCSSourceControlModule.h"

#include "AVCSSourceControlProvider.h"
#include "AVCSWorkers.h"
#include "Features/IModularFeatures.h"
#include "Modules/ModuleManager.h"

namespace
{
	const FName SourceControlFeature(TEXT("SourceControl"));
}

FAVCSSourceControlModule::FAVCSSourceControlModule() = default;
FAVCSSourceControlModule::~FAVCSSourceControlModule() = default;

void FAVCSSourceControlModule::StartupModule()
{
	Provider = MakeUnique<FAVCSSourceControlProvider>();
	AVCSRegisterWorkers(*Provider);
	IModularFeatures::Get().RegisterModularFeature(SourceControlFeature, Provider.Get());
}

void FAVCSSourceControlModule::ShutdownModule()
{
	if (Provider.IsValid())
	{
		Provider->Close();
		IModularFeatures::Get().UnregisterModularFeature(SourceControlFeature, Provider.Get());
		Provider.Reset();
	}
}

IMPLEMENT_MODULE(FAVCSSourceControlModule, AVCSSourceControl);
