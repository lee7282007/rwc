import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

/// The app's dark palette (design 2026-10-11: rows "Mac 桌面版" and the
/// phone boards). The desktop and the phone share it.
abstract final class PbColors {
  static const Color bg = Color(0xFF0A101C);
  static const Color sidebar = Color(0xFF0D1424);
  static const Color surface = Color(0xFF121A2B);
  static const Color surface2 = Color(0xFF1A2438);

  static const Color text = Color(0xFFEEF2F8);
  static const Color text2 = Color(0xFFA3AEC2);
  static const Color text3 = Color(0xFF7C89A1);
  static const Color text4 = Color(0xFF8F9BB2);

  /// The accent, and the text that sits on it.
  static const Color amber = Color(0xFFFFB454);
  static const Color onAmber = Color(0xFF201503);

  /// Progress and information.
  static const Color cyan = Color(0xFF62D2E8);

  /// Warnings and offline.
  static const Color coral = Color(0xFFFF8B73);

  /// OK and linked.
  static const Color green = Color(0xFF7FD8A6);

  /// Avatar tone only.
  static const Color violet = Color(0xFFC3A6FF);

  static const Color hairline = Color(0x12FFFFFF); // white 7%
  static const Color border = Color(0x24FFFFFF); // white 14%
  static const Color amberTint = Color(0x24FFB454); // amber 14%
  static const Color amberTintBorder = Color(0x38FFB454); // amber 22%
  static const Color coralBorder = Color(0x4DFF8B73); // coral 30%

  /// Pills and buttons that sit over a photo: bg at 72%.
  static const Color overlay = Color(0xB80A101C);

  /// A switch's track when it is off.
  static const Color switchOffTrack = Color(0xFF2A354C);
}

abstract final class PbRadii {
  static const double navPill = 14;
  static const double card = 22;
  static const double statusCard = 18;
  static const double row = 16;
  static const double thumb = 10;
}

abstract final class PbFonts {
  /// The macOS system font, the family Material's macOS typography uses.
  /// Component text styles (buttons, dialogs) replace the typography's
  /// style rather than merge with it, so they name it themselves.
  static const String text = '.AppleSystemUIFont';

  /// Numbers and paths.
  static const String mono = 'Menlo';

  /// Behind the system font: Chinese text on a Mac, and on Windows, which
  /// has neither family above, Segoe UI with Microsoft YaHei for Chinese.
  /// Left to itself Windows picks a Chinese font per character, often a
  /// Japanese one, so the text looks patched together.
  static const List<String> fallback = [
    'PingFang SC',
    'Segoe UI',
    'Microsoft YaHei UI',
    'Microsoft YaHei',
  ];

  /// Behind [mono]: Consolas on Windows, then Chinese text.
  static const List<String> monoFallback = [
    'Consolas',
    'PingFang SC',
    'Microsoft YaHei UI',
  ];

  /// The phone's text font: the family Material's iOS typography uses, so
  /// component text (buttons, dialogs) matches the rest. Android has no such
  /// family and falls back to its own system font.
  static const String phoneText = 'CupertinoSystemText';

  /// Numbers on the phone: Menlo on iOS, the system monospace on Android.
  static const List<String> phoneMonoFallback = ['monospace', 'PingFang SC'];
}

WidgetStateProperty<T> _states<T>(T selected, T other) =>
    WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected) ? selected : other);

/// The dark theme for the desktop tree. Stock widgets restyle themselves
/// from it, so pages only need the odd token from [PbColors].
ThemeData pbDesktopTheme() => _pbTheme(textFamily: PbFonts.text);

/// The dark theme for the phone tree: the desktop's, in the phone's system
/// font, with light status-bar icons.
ThemeData pbPhoneTheme() {
  final theme = _pbTheme(textFamily: PbFonts.phoneText);
  return theme.copyWith(
    appBarTheme: theme.appBarTheme.copyWith(
      systemOverlayStyle: SystemUiOverlayStyle.light,
    ),
    adaptations: const [_KeepSwitchTheme()],
  );
}

/// Switch.adaptive drops the switch theme on iOS and draws Cupertino green;
/// the phone keeps the design's amber switch there too.
class _KeepSwitchTheme extends Adaptation<SwitchThemeData> {
  const _KeepSwitchTheme();

  @override
  SwitchThemeData adapt(ThemeData theme, SwitchThemeData defaultValue) =>
      defaultValue;
}

ThemeData _pbTheme({required String textFamily}) {
  const scheme = ColorScheme(
    brightness: Brightness.dark,
    primary: PbColors.amber,
    onPrimary: PbColors.onAmber,
    primaryContainer: Color(0xFF3A2C17),
    onPrimaryContainer: PbColors.amber,
    secondary: PbColors.cyan,
    onSecondary: Color(0xFF04222A),
    secondaryContainer: Color(0xFF173A45),
    onSecondaryContainer: PbColors.cyan,
    tertiary: PbColors.green,
    onTertiary: Color(0xFF07241A),
    error: PbColors.coral,
    onError: Color(0xFF2B0B04),
    errorContainer: Color(0xFF45231E),
    onErrorContainer: PbColors.coral,
    surface: PbColors.bg,
    onSurface: PbColors.text,
    onSurfaceVariant: PbColors.text2,
    surfaceContainerLowest: PbColors.bg,
    surfaceContainerLow: PbColors.surface,
    surfaceContainer: PbColors.surface,
    surfaceContainerHigh: PbColors.surface2,
    surfaceContainerHighest: Color(0xFF222D44),
    outline: PbColors.border,
    outlineVariant: PbColors.hairline,
    inverseSurface: PbColors.text,
    onInverseSurface: PbColors.bg,
    inversePrimary: Color(0xFF8A5A12),
    shadow: Colors.black,
    scrim: Colors.black,
    surfaceTint: Colors.transparent,
  );

  const pill = StadiumBorder();
  final buttonText = TextStyle(
      fontFamily: textFamily,
      fontFamilyFallback: PbFonts.fallback,
      fontSize: 14,
      fontWeight: FontWeight.w600);
  const buttonSize = Size(64, 44);
  const buttonPadding = EdgeInsets.symmetric(horizontal: 20);

  OutlineInputBorder field(Color color, [double width = 1]) =>
      OutlineInputBorder(
        borderRadius: BorderRadius.circular(PbRadii.row),
        borderSide: BorderSide(color: color, width: width),
      );

  return ThemeData(
    useMaterial3: true,
    brightness: Brightness.dark,
    colorScheme: scheme,
    fontFamilyFallback: PbFonts.fallback,
    scaffoldBackgroundColor: PbColors.bg,
    canvasColor: PbColors.bg,
    cardColor: PbColors.surface,
    dividerColor: PbColors.hairline,
    hoverColor: Colors.white.withValues(alpha: 0.04),
    focusColor: PbColors.amber.withValues(alpha: 0.18),
    highlightColor: Colors.white.withValues(alpha: 0.05),
    splashColor: Colors.white.withValues(alpha: 0.06),
    disabledColor: PbColors.text3,
    appBarTheme: const AppBarTheme(
      backgroundColor: PbColors.bg,
      foregroundColor: PbColors.text,
      elevation: 0,
      scrolledUnderElevation: 0,
      surfaceTintColor: Colors.transparent,
    ),
    cardTheme: CardThemeData(
      color: PbColors.surface,
      elevation: 0,
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.card),
        side: const BorderSide(color: PbColors.hairline),
      ),
    ),
    listTileTheme: ListTileThemeData(
      iconColor: PbColors.text2,
      textColor: PbColors.text,
      selectedColor: PbColors.amber,
      selectedTileColor: PbColors.amberTint,
      subtitleTextStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text2,
          fontSize: 13),
      shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(PbRadii.row)),
    ),
    dividerTheme: const DividerThemeData(
      color: PbColors.hairline,
      thickness: 1,
      space: 1,
    ),
    switchTheme: SwitchThemeData(
      thumbColor: _states(PbColors.onAmber, PbColors.text2),
      trackColor: _states(PbColors.amber, PbColors.switchOffTrack),
      trackOutlineColor: const WidgetStatePropertyAll(Colors.transparent),
    ),
    checkboxTheme: CheckboxThemeData(
      fillColor: _states(PbColors.amber, Colors.transparent),
      checkColor: const WidgetStatePropertyAll(PbColors.onAmber),
      side: const BorderSide(color: PbColors.text3, width: 1.5),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(5)),
    ),
    radioTheme: RadioThemeData(
      fillColor: _states(PbColors.amber, PbColors.text3),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        backgroundColor: PbColors.amber,
        foregroundColor: PbColors.onAmber,
        disabledBackgroundColor: PbColors.surface2,
        disabledForegroundColor: PbColors.text3,
        minimumSize: buttonSize,
        padding: buttonPadding,
        shape: pill,
        textStyle: buttonText,
      ),
    ),
    elevatedButtonTheme: ElevatedButtonThemeData(
      style: ElevatedButton.styleFrom(
        backgroundColor: PbColors.surface2,
        foregroundColor: PbColors.text,
        disabledBackgroundColor: PbColors.surface,
        disabledForegroundColor: PbColors.text3,
        elevation: 0,
        minimumSize: buttonSize,
        padding: buttonPadding,
        shape: pill,
        textStyle: buttonText,
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        foregroundColor: PbColors.text,
        disabledForegroundColor: PbColors.text3,
        side: const BorderSide(color: PbColors.border),
        minimumSize: buttonSize,
        padding: buttonPadding,
        shape: pill,
        textStyle: buttonText,
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: TextButton.styleFrom(
        foregroundColor: PbColors.amber,
        disabledForegroundColor: PbColors.text3,
        shape: pill,
        textStyle: buttonText,
      ),
    ),
    iconButtonTheme: IconButtonThemeData(
      style: IconButton.styleFrom(
        foregroundColor: PbColors.text2,
        disabledForegroundColor: PbColors.text3,
        highlightColor: Colors.white.withValues(alpha: 0.06),
      ),
    ),
    floatingActionButtonTheme: const FloatingActionButtonThemeData(
      backgroundColor: PbColors.amber,
      foregroundColor: PbColors.onAmber,
      shape: StadiumBorder(),
    ),
    inputDecorationTheme: InputDecorationTheme(
      filled: true,
      fillColor: PbColors.surface,
      hintStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text3),
      labelStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text2),
      floatingLabelStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.amber),
      helperStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text2),
      prefixIconColor: PbColors.text2,
      suffixIconColor: PbColors.text2,
      border: field(PbColors.border),
      enabledBorder: field(PbColors.border),
      disabledBorder: field(PbColors.hairline),
      focusedBorder: field(PbColors.amber, 1.5),
      errorBorder: field(PbColors.coral),
      focusedErrorBorder: field(PbColors.coral, 1.5),
    ),
    textSelectionTheme: TextSelectionThemeData(
      cursorColor: PbColors.amber,
      selectionColor: PbColors.amber.withValues(alpha: 0.30),
      selectionHandleColor: PbColors.amber,
    ),
    segmentedButtonTheme: SegmentedButtonThemeData(
      style: ButtonStyle(
        backgroundColor: _states(PbColors.surface2, PbColors.surface),
        foregroundColor: _states(PbColors.text, PbColors.text2),
        iconColor: _states(PbColors.text, PbColors.text2),
        side:
            const WidgetStatePropertyAll(BorderSide(color: PbColors.hairline)),
        shape: const WidgetStatePropertyAll(pill),
        textStyle: WidgetStatePropertyAll(TextStyle(
            fontFamily: textFamily,
            fontFamilyFallback: PbFonts.fallback,
            fontSize: 13,
            fontWeight: FontWeight.w600)),
      ),
    ),
    chipTheme: ChipThemeData(
      backgroundColor: PbColors.surface,
      selectedColor: PbColors.amberTint,
      disabledColor: PbColors.surface,
      checkmarkColor: PbColors.amber,
      deleteIconColor: PbColors.text2,
      labelStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text2,
          fontSize: 13,
          fontWeight: FontWeight.w600),
      secondaryLabelStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.amber,
          fontSize: 13,
          fontWeight: FontWeight.w600),
      side: BorderSide(color: PbColors.hairline),
      shape: StadiumBorder(),
    ),
    dialogTheme: DialogThemeData(
      backgroundColor: PbColors.surface,
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.card),
        side: const BorderSide(color: PbColors.hairline),
      ),
      titleTextStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text,
          fontSize: 18,
          height: 26 / 18,
          fontWeight: FontWeight.w700),
      contentTextStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text2,
          fontSize: 14),
    ),
    popupMenuTheme: PopupMenuThemeData(
      color: PbColors.surface2,
      surfaceTintColor: Colors.transparent,
      elevation: 8,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(PbRadii.navPill),
        side: const BorderSide(color: PbColors.hairline),
      ),
      textStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text,
          fontSize: 14),
    ),
    menuTheme: const MenuThemeData(
      style: MenuStyle(
        backgroundColor: WidgetStatePropertyAll(PbColors.surface2),
        surfaceTintColor: WidgetStatePropertyAll(Colors.transparent),
      ),
    ),
    snackBarTheme: SnackBarThemeData(
      backgroundColor: PbColors.surface2,
      contentTextStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text,
          fontSize: 14),
      actionTextColor: PbColors.amber,
      closeIconColor: PbColors.text2,
      shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(PbRadii.navPill)),
    ),
    tooltipTheme: TooltipThemeData(
      decoration: BoxDecoration(
        color: PbColors.surface2,
        borderRadius: BorderRadius.circular(PbRadii.thumb),
        border: Border.all(color: PbColors.border),
      ),
      textStyle: TextStyle(
          fontFamily: textFamily,
          fontFamilyFallback: PbFonts.fallback,
          color: PbColors.text,
          fontSize: 12,
          height: 1.4),
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
    ),
    scrollbarTheme: ScrollbarThemeData(
      thumbColor: WidgetStatePropertyAll(Colors.white.withValues(alpha: 0.18)),
      radius: const Radius.circular(8),
    ),
    progressIndicatorTheme: const ProgressIndicatorThemeData(
      color: PbColors.cyan,
      linearTrackColor: PbColors.surface2,
      circularTrackColor: Colors.transparent,
    ),
    sliderTheme: const SliderThemeData(
      activeTrackColor: PbColors.amber,
      inactiveTrackColor: PbColors.surface2,
      thumbColor: PbColors.amber,
    ),
    tabBarTheme: const TabBarThemeData(
      labelColor: PbColors.amber,
      unselectedLabelColor: PbColors.text2,
      indicatorColor: PbColors.amber,
      dividerColor: PbColors.hairline,
    ),
    bottomSheetTheme: const BottomSheetThemeData(
      backgroundColor: PbColors.surface,
      surfaceTintColor: Colors.transparent,
    ),
  );
}
