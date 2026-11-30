pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}
dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}
rootProject.name = "AnyConnectMobile"
include(":app")

// 路由容量探针只在复测时用，而且要求 ../bin/data/china_ip_list.txt 的固定快照（桌面端已删除）。
// 默认不参与构建，免得拖慢甚至卡死主程序的编译；需要时加 -ProuteProbe。
if (providers.gradleProperty("routeProbe").isPresent) {
    include(":route-probe", ":route-probe-sender")
}
