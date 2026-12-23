import 'dart:io';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_foreground_task/flutter_foreground_task.dart';
import 'package:window_manager/window_manager.dart';
import 'screens/login_screen.dart';
import 'screens/main_screen.dart';
import 'desktop/desktop_app.dart';
import 'theme/pb_theme.dart';
import 'services/app_logger.dart';
import 'services/node_credentials.dart';
import 'services/auth_service.dart';
import 'services/foreground_backup_service.dart';
import 'services/launch_actions.dart';
import 'dispatch/dispatch_push.dart';

bool get isDesktop =>
    Platform.isWindows || Platform.isMacOS || Platform.isLinux;

void main() async {
  WidgetsFlutterBinding.ensureInitialized();

  // Node requests carry the signed-in account's token; wire up where it comes
  // from before anything can issue one.
  NodeCredentials.configure(() => AuthService().getAccessToken());
  await NodeCredentials.refresh();
  await NodeCredentials.loadDeviceToken();

  await AppLogger.instance.init();
  AppLogger.instance.installErrorHooks();
  appLog('app', '启动 platform=${Platform.operatingSystem}');

  if (isDesktop) {
    await windowManager.ensureInitialized();
    // On a Mac the content runs under the title bar, its window buttons
    // over the sidebar. Windows hides its buttons along with a hidden title
    // bar, so it keeps its own, dark to match.
    final windowOptions = WindowOptions(
      size: const Size(1200, 800),
      minimumSize: const Size(900, 600),
      center: true,
      title: 'RWC',
      titleBarStyle:
          Platform.isMacOS ? TitleBarStyle.hidden : TitleBarStyle.normal,
      backgroundColor: PbColors.bg,
    );
    await windowManager.waitUntilReadyToShow(windowOptions, () async {
      if (Platform.isWindows) {
        await windowManager.setBrightness(Brightness.dark);
      }
      await windowManager.setBackgroundColor(PbColors.bg);
      await windowManager.setHasShadow(true);
      await windowManager.show();
      await windowManager.focus();
    });
  }

  if (Platform.isAndroid) {
    FlutterForegroundTask.initCommunicationPort();
    await ForegroundBackupService.init();
  }

  // Opened from the 开始录音 widget or icon menu: the 音频 page picks it up.
  if (Platform.isIOS) {
    await LaunchActions.init();
    LaunchActions.startRecording.addListener(() {
      if (LaunchActions.startRecording.value) appLog('app', '桌面入口: 开始录音');
    });
    // 调度助手's notifications: a tap that opened the app opens 助手.
    await DispatchPush.init();
  }

  runApp(const RWCApp());
}

class RWCApp extends StatelessWidget {
  const RWCApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: 'RWC',
      navigatorKey: DispatchPush.navigatorKey,
      debugShowCheckedModeBanner: false,
      // The phone is dark (design 2026-10-11). The desktop keeps this light
      // app theme for its login screen and dresses its own tree in
      // DesktopShell.
      theme: isDesktop ? _desktopAppTheme : pbPhoneTheme(),
      // Light status-bar icons on every phone screen, those without an
      // AppBar included.
      builder: isDesktop
          ? null
          : (context, child) => AnnotatedRegion<SystemUiOverlayStyle>(
                value: SystemUiOverlayStyle.light,
                child: child!,
              ),
      darkTheme: ThemeData(
        colorScheme: ColorScheme.fromSeed(
          seedColor: const Color(0xFF0071E3),
          brightness: Brightness.dark,
        ),
        useMaterial3: true,
      ),
      themeMode: ThemeMode.light,
      home: isDesktop ? const DesktopAuthGate() : const MobileAuthGate(),
    );
  }
}

final ThemeData _desktopAppTheme = ThemeData(
  colorScheme: ColorScheme.fromSeed(
    seedColor: const Color(0xFF0071E3),
    brightness: Brightness.light,
  ),
  scaffoldBackgroundColor: Colors.white,
  appBarTheme: const AppBarTheme(
    backgroundColor: Colors.white,
    foregroundColor: Colors.black,
    elevation: 0,
    scrolledUnderElevation: 0.5,
  ),
  useMaterial3: true,
);

/// Mobile: checks login state → LoginScreen or HomeScreen.
class MobileAuthGate extends StatefulWidget {
  const MobileAuthGate({super.key});

  @override
  State<MobileAuthGate> createState() => _MobileAuthGateState();
}

class _MobileAuthGateState extends State<MobileAuthGate> {
  final _authService = AuthService();
  bool _checking = true;
  bool _loggedIn = false;

  @override
  void initState() {
    super.initState();
    _checkAuth();
  }

  Future<void> _checkAuth() async {
    final loggedIn = await _authService.isLoggedIn();
    if (mounted) {
      setState(() {
        _loggedIn = loggedIn;
        _checking = false;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_checking) {
      return const Scaffold(
        body: Center(child: CircularProgressIndicator()),
      );
    }

    if (!_loggedIn) {
      return LoginScreen(
        onLoginSuccess: () {
          setState(() => _loggedIn = true);
        },
      );
    }

    return const MainScreen();
  }
}

/// Desktop: checks login state → LoginScreen or DesktopApp.
class DesktopAuthGate extends StatefulWidget {
  const DesktopAuthGate({super.key});

  @override
  State<DesktopAuthGate> createState() => _DesktopAuthGateState();
}

class _DesktopAuthGateState extends State<DesktopAuthGate> {
  final _authService = AuthService();
  bool _checking = true;
  bool _loggedIn = false;

  @override
  void initState() {
    super.initState();
    _checkAuth();
  }

  Future<void> _checkAuth() async {
    final loggedIn = await _authService.isLoggedIn();
    if (mounted) {
      setState(() {
        _loggedIn = loggedIn;
        _checking = false;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_checking) {
      return const Scaffold(
        body: Center(child: CircularProgressIndicator()),
      );
    }

    if (!_loggedIn) {
      return LoginScreen(
        onLoginSuccess: () {
          setState(() => _loggedIn = true);
        },
      );
    }

    return const DesktopApp();
  }
}
