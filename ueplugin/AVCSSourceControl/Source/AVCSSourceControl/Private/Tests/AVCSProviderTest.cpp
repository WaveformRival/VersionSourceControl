// The list of the window of Revision Control is made of the modular features, so
// AVCS must be one of them and have its name.

#include "Features/IModularFeatures.h"
#include "ISourceControlProvider.h"
#include "Misc/AutomationTest.h"
#include "Widgets/SWidget.h"

#if WITH_DEV_AUTOMATION_TESTS

IMPLEMENT_SIMPLE_AUTOMATION_TEST(FAVCSProviderListedTest, "AVCS.Provider.Listed",
	EAutomationTestFlags::EditorContext | EAutomationTestFlags::EngineFilter)

bool FAVCSProviderListedTest::RunTest(const FString& Parameters)
{
	const TArray<ISourceControlProvider*> Providers =
		IModularFeatures::Get().GetModularFeatureImplementations<ISourceControlProvider>(TEXT("SourceControl"));
	TArray<FString> Names;
	const ISourceControlProvider* AVCS = nullptr;
	for (const ISourceControlProvider* Provider : Providers)
	{
		Names.Add(Provider->GetName().ToString());
		if (Provider->GetName() == TEXT("AVCS"))
		{
			AVCS = Provider;
		}
	}
	AddInfo(FString::Printf(TEXT("Revision control providers: %s"), *FString::Join(Names, TEXT(", "))));

	if (!TestNotNull(TEXT("AVCS is a provider of revision control"), AVCS))
	{
		return false;
	}
	TestFalse(TEXT("it is not available without a connection"), AVCS->IsAvailable());
	TestTrue(TEXT("it has its settings widget"), AVCS->MakeSettingsWidget()->GetDesiredSize().X >= 0.0f);
	return true;
}

#endif
