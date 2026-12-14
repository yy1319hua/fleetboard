import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_localizations/flutter_localizations.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import 'core/theme/app_theme.dart';
import 'core/widgets/responsive.dart';
import 'features/account/presentation/account_page.dart';
import 'features/alert_rules/presentation/alert_rules_page.dart';
import 'features/alerts/presentation/alert_detail_page.dart';
import 'features/audit/presentation/audit_page.dart';
import 'features/compose/presentation/compose_page.dart';
import 'features/resources/presentation/resources_tab.dart';
import 'features/system/presentation/panel_upgrade_page.dart';
import 'features/system/presentation/upgrade_history_page.dart';
import 'features/alerts/presentation/alerts_page.dart';
import 'features/auth/application/auth_notifier.dart';
import 'features/auth/presentation/login_page.dart';
import 'features/containers/presentation/containers_page.dart';
import 'features/emergency/presentation/update_task_page.dart';
import 'features/overview/application/overview_notifier.dart';
import 'features/overview/domain/bootstrap.dart';
import 'features/overview/presentation/overview_page.dart';
import 'features/overview/presentation/server_detail_page.dart';
import 'features/servers/application/servers_provider.dart';
import 'features/servers/presentation/server_wizard_page.dart';
import 'features/servers/presentation/servers_page.dart';
import 'features/settings/presentation/settings_monitor_page.dart';
import 'features/settings/presentation/settings_page.dart';
import 'features/settings/presentation/settings_push_page.dart';
import 'features/settings/presentation/settings_security_page.dart';
import 'features/updater/presentation/about_page.dart';
import 'features/terminal/presentation/terminal_page.dart';

/// 全局 ScaffoldMessenger 键：供 App 生命周期层在 onResumed 弹 Toast（7 天硬墙预警）。
final GlobalKey<ScaffoldMessengerState> rootScaffoldMessengerKey =
    GlobalKey<ScaffoldMessengerState>();

final GlobalKey<NavigatorState> _rootNavigatorKey =
    GlobalKey<NavigatorState>(debugLabel: 'root');
final GlobalKey<NavigatorState> _shellNavigatorKey =
    GlobalKey<NavigatorState>(debugLabel: 'shell');

/// 将 AuthNotifier 的状态流桥接为 go_router 的刷新信号（登录态变化即重算重定向）。
class _StreamListenable extends ChangeNotifier {
  _StreamListenable(Stream<dynamic> stream) {
    _sub = stream.listen((_) => notifyListeners());
  }
  late final StreamSubscription<dynamic> _sub;
  @override
  void dispose() {
    _sub.cancel();
    super.dispose();
  }
}

/// 应用根组件：ProviderScope（main 注入）+ MaterialApp.router。
///
/// 同时是生命周期观察者：
///  - 冷启动 initState 触发 AuthNotifier.tryRestore；
///  - onResumed 触发 access 静默续期（含 7 天硬墙预警）+ 总览前台补拉（更新未读告警）。
class App extends ConsumerStatefulWidget {
  const App({super.key});

  @override
  ConsumerState<App> createState() => _AppState();
}

class _AppState extends ConsumerState<App> with WidgetsBindingObserver {
  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    // 冷启动恢复会话（含 access 临近过期预刷新）。
    Future.microtask(
      () => ref.read(authNotifierProvider.notifier).tryRestore(),
    );
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state != AppLifecycleState.resumed) return;
    final auth = ref.read(authNotifierProvider.notifier);
    auth.ensureFreshAccessOnResume().then((status) {
      if (status == RefreshWallStatus.warn && mounted) {
        rootScaffoldMessengerKey.currentState?.showSnackBar(
          const SnackBar(
            content: Text('登录即将过期，请尽快重新登录'),
            duration: Duration(seconds: 4),
          ),
        );
      }
    });
    // 前台补拉总览，更新未读告警（B2 到达）。
    ref.read(overviewProvider.notifier).refresh();
  }

  @override
  Widget build(BuildContext context) {
    final router = ref.watch(goRouterProvider);
    return MaterialApp.router(
      title: 'Fleetboard',
      // 默认中文：目标用户为中文用户，且能保证系统级文本选择菜单
      // （剪切/复制/粘贴/全选）始终为中文，不随系统语言回落英文。
      locale: const Locale('zh', 'CN'),
      supportedLocales: const <Locale>[
        Locale('zh', 'CN'),
        Locale('en'),
      ],
      localizationsDelegates: const <LocalizationsDelegate<dynamic>>[
        GlobalMaterialLocalizations.delegate,
        GlobalWidgetsLocalizations.delegate,
        GlobalCupertinoLocalizations.delegate,
      ],
      theme: buildAppTheme(),
      routerConfig: router,
      scaffoldMessengerKey: rootScaffoldMessengerKey,
      debugShowCheckedModeBanner: false,
    );
  }
}

/// 路由表（M9.2 接 AuthNotifier 鉴权重定向）。
///
/// 未登录访问受保护路由 -> 重定向 /login；已登录访问 /login -> 重定向 /overview。
/// alerts/emergency 页 M9.3/4 才填业务，本步沿用占位页。
final goRouterProvider = Provider<GoRouter>((ref) {
  final authNotifier = ref.watch(authNotifierProvider.notifier);
  return GoRouter(
    initialLocation: '/overview',
    navigatorKey: _rootNavigatorKey,
    refreshListenable: _StreamListenable(authNotifier.stream),
    redirect: (BuildContext context, GoRouterState state) {
      final auth = ref.read(authNotifierProvider);
      final loggingIn = state.matchedLocation == '/login';
      // 冷启动恢复中：暂不跳转（由页面显示 loading）。
      if (!auth.initialized) return null;
      if (!auth.isAuthed) return loggingIn ? null : '/login';
      if (loggingIn) return '/overview';
      return null;
    },
    routes: <RouteBase>[
      GoRoute(
        path: '/login',
        builder: (context, state) => const LoginPage(),
      ),
      ShellRoute(
        navigatorKey: _shellNavigatorKey,
        builder: (context, state, child) =>
            AppShell(state: state, child: child),
        routes: <RouteBase>[
          GoRoute(
            path: '/overview',
            builder: (context, state) => const OverviewPage(),
          ),
          GoRoute(
            path: '/settings',
            builder: (context, state) => const SettingsPage(),
            routes: <RouteBase>[
              // M11：设置子页统一全屏 push。
              // 留在 Shell 内的话底部导航栏会占掉 80dp，360dp 宽屏幕软键盘弹起后
              // 只剩约 316dp 可视高度，「表单 + 保存条」会被压到看不见输入内容。
              GoRoute(
                path: 'push',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const SettingsPushPage(),
              ),
              GoRoute(
                path: 'monitor',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const SettingsMonitorPage(),
              ),
              GoRoute(
                path: 'security',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const SettingsSecurityPage(),
              ),
              // 账户：改用户名与改密码是两个心智模型（一个是登录名，一个是凭据），
              // 但都属「我是谁」，所以挂同一入口下分两页。
              GoRoute(
                path: 'account',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const AccountPage(),
              ),
              GoRoute(
                path: 'alert-rules',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const AlertRulesPage(),
              ),
              GoRoute(
                path: 'audit',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const AuditPage(),
              ),
              // 面板自更新：只作用于「当前连接的那台面板」。
              // 管理的机器上没有面板，别把这两个入口做成按服务器维度。
              GoRoute(
                path: 'upgrade',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const PanelUpgradePage(),
                routes: <RouteBase>[
                  GoRoute(
                    path: 'history',
                    parentNavigatorKey: _rootNavigatorKey,
                    builder: (context, state) => const UpgradeHistoryPage(),
                  ),
                ],
              ),
              GoRoute(
                path: 'servers',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const ServersPage(),
                routes: <RouteBase>[
                  GoRoute(
                    path: 'new',
                    parentNavigatorKey: _rootNavigatorKey,
                    builder: (context, state) => const ServerWizardPage(),
                  ),
                  GoRoute(
                    path: 'edit/:id',
                    parentNavigatorKey: _rootNavigatorKey,
                    // 正常入口（列表 / 详情）用 extra 直接带对象；深链接没有 extra，
                    // 回退到列表 provider 里查，保证冷启动直达也能用。
                    builder: (context, state) {
                      final extra = state.extra;
                      if (extra is Server) {
                        return ServerWizardPage(server: extra);
                      }
                      return _EditServerLoader(
                        serverId: int.tryParse(
                          state.pathParameters['id'] ?? '',
                        ),
                      );
                    },
                  ),
                ],
              ),
              // 关于页：版本号 / 构建号 + 自分发 APK 的检查更新闭环（M9.5b）。
              GoRoute(
                path: 'about',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => const AboutPage(),
              ),
            ],
          ),
      // 告警不在底部 Tab 里，而是从总览右上角铃铛 push 上来的二级页。
      // 放在 Shell 外层是有意的：留在 Shell 内的话，底部两个 Tab 没有一个是
      // 当前页（index 会退化成 0，出现「高亮总览却在看告警」的矛盾）。
      GoRoute(
        path: '/alerts',
        builder: (context, state) => const AlertsPage(),
        routes: <RouteBase>[
          GoRoute(
            path: ':alertId',
            builder: (context, state) => AlertDetailPage(
              alertId: state.pathParameters['alertId'] ?? '',
            ),
          ),
        ],
      ),
          GoRoute(
            path: '/servers/:serverId',
            builder: (context, state) => ServerDetailPage(
              serverId: state.pathParameters['serverId'] ?? '',
              // 段位直达：/servers/3?tab=监控
              initialTab: state.uri.queryParameters['tab'],
            ),
            routes: <RouteBase>[
              GoRoute(
                path: 'containers',
                builder: (context, state) => ContainersPage(
                  serverId: state.pathParameters['serverId'] ?? '',
                ),
              ),
              GoRoute(
                path: 'update',
                builder: (context, state) => UpdateTaskPage(
                  serverId: state.pathParameters['serverId'] ?? '',
                ),
              ),
              GoRoute(
                path: 'compose',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => ComposePage(
                  serverId: int.tryParse(
                        state.pathParameters['serverId'] ?? '',
                      ) ??
                      0,
                ),
              ),
              // 资源（镜像/网络/卷）原本设计为详情页内的段，但它和
              // 「文件」「容器」不同：不需要频繁在段之间来回切，
              // 且镜像列表条目长，独立全屏能多显示两行。故做成子路由。
              // 终端走 root navigator：它要全屏、要避开底部 Tab 壳，
              // 且键盘弹出时整个页面会重排，套在 ShellRoute 里会连带底部栏闪动。
              GoRoute(
                path: 'terminal',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => TerminalPage(
                  serverId: int.tryParse(
                        state.pathParameters['serverId'] ?? '',
                      ) ??
                      0,
                ),
              ),
              GoRoute(
                path: 'resources',
                parentNavigatorKey: _rootNavigatorKey,
                builder: (context, state) => Scaffold(
                  appBar: AppBar(title: const Text('资源')),
                  body: ResourcesTab(
                    serverId: int.tryParse(
                          state.pathParameters['serverId'] ?? '',
                        ) ??
                        0,
                  ),
                ),
              ),
            ],
          ),
        ],
      ),
    ],
  );
});

class _TabItem {
  const _TabItem({
    required this.path,
    required this.label,
    required this.icon,
  });
  final String path;
  final String label;
  final IconData icon;
}

/// 底部 Tab 壳（总览 / 设置）。
///
/// 通知不再是 Tab：它与总览右上角的铃铛是同一件事，而底部一格的机会成本
/// 很高（每次开 App 都会看到）。未读角标改由铃铛承担，仍读
/// OverviewNotifier 的 unreadAlerts（前台轮询 / onResumed 持续更新）。
class AppShell extends ConsumerWidget {
  const AppShell({
    super.key,
    required this.state,
    required this.child,
  });
  final GoRouterState state;
  final Widget child;

  static const List<_TabItem> _tabs = <_TabItem>[
    _TabItem(path: '/overview', label: '总览', icon: Icons.dashboard_outlined),
    _TabItem(path: '/settings', label: '设置', icon: Icons.settings_outlined),
  ];

  int get _currentIndex {
    final location = state.matchedLocation;
    for (var i = 0; i < _tabs.length; i++) {
      if (location.startsWith(_tabs[i].path)) return i;
    }
    return 0;
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final index = _currentIndex;

    Icon navIcon(_TabItem t) => Icon(t.icon);

    // 三档断点（DESIGN.md §8）：
    //   <600  底部 Tab（手机，现状）
    //   600–1024 窄侧栏，仅选中项显示文字
    //   ≥1024  侧栏常显文字 + 内容区限宽 1440
    return LayoutBuilder(
      builder: (context, constraints) {
        final width = constraints.maxWidth;
        if (AppBreakpoints.isCompact(width)) {
          return Scaffold(
            body: child,
            bottomNavigationBar: NavigationBar(
              selectedIndex: index,
              onDestinationSelected: (i) => context.go(_tabs[i].path),
              destinations: _tabs
                  .map(
                    (t) => NavigationDestination(
                      icon: navIcon(t),
                      label: t.label,
                    ),
                  )
                  .toList(),
            ),
          );
        }
        return Scaffold(
          body: Row(
            children: <Widget>[
              NavigationRail(
                selectedIndex: index,
                onDestinationSelected: (i) => context.go(_tabs[i].path),
                labelType: AppBreakpoints.isExpanded(width)
                    ? NavigationRailLabelType.all
                    : NavigationRailLabelType.selected,
                backgroundColor: AppColors.s1,
                indicatorColor: AppColors.accentSoft,
                destinations: _tabs
                    .map(
                      (t) => NavigationRailDestination(
                        icon: navIcon(t),
                        label: Text(t.label),
                      ),
                    )
                    .toList(),
              ),
              const VerticalDivider(width: 1),
              Expanded(child: ResponsiveContent(child: child)),
            ],
          ),
        );
      },
    );
  }
}

/// 编辑页的深链接兜底：手上没有 Server 对象（冷启动直达 `edit/:id`）时，
/// 从服务器列表里查出来再进表单。
class _EditServerLoader extends ConsumerWidget {
  const _EditServerLoader({required this.serverId});

  final int? serverId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final id = serverId;
    if (id == null) {
      return Scaffold(
        appBar: AppBar(title: const Text('编辑服务器')),
        body: const Center(child: Text('服务器编号无效，请返回重试')),
      );
    }
    final servers = ref.watch(serversProvider);
    return servers.when(
      loading: () => Scaffold(
        appBar: AppBar(title: const Text('编辑服务器')),
        body: const Center(child: CircularProgressIndicator()),
      ),
      error: (Object e, _) => Scaffold(
        appBar: AppBar(title: const Text('编辑服务器')),
        body: const Center(child: Text('读取服务器信息失败，请返回重试')),
      ),
      data: (list) {
        final server = list.where((s) => s.id == id).firstOrNull;
        if (server == null) {
          return Scaffold(
            appBar: AppBar(title: const Text('编辑服务器')),
            body: const Center(child: Text('服务器不存在或已被删除')),
          );
        }
        return ServerWizardPage(server: server);
      },
    );
  }
}
