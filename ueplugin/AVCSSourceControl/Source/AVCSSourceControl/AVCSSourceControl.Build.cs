using UnrealBuildTool;

public class AVCSSourceControl : ModuleRules
{
	public AVCSSourceControl(ReadOnlyTargetRules Target) : base(Target)
	{
		PCHUsage = PCHUsageMode.UseExplicitOrSharedPCHs;
		PrivateDependencyModuleNames.AddRange(new string[] {
			"Core", "CoreUObject", "Engine", "Slate", "SlateCore", "InputCore",
			"SourceControl", "Json", "Projects", "ToolMenus", "UnrealEd", "AssetRegistry"
		});
	}
}
