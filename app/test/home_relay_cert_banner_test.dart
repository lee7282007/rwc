import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/screens/home_screen.dart';
import 'package:rwc_app/services/relay_cert_status.dart';
import 'package:rwc_app/theme/pb_theme.dart';
import 'package:rwc_app/widgets/relay_cert_banner.dart';

void main() {
  test('the photo grid starts below the relay certificate banner', () {
    final plain = homeLibraryHeaderExtent(
        topPadding: 47, searchActive: false, relayWarning: false);
    final warned = homeLibraryHeaderExtent(
        topPadding: 47, searchActive: false, relayWarning: true);
    expect(plain, 47 + 62);
    expect(warned, plain + homeRelayCertBannerExtent);
    expect(
      homeLibraryHeaderExtent(
          topPadding: 47, searchActive: true, relayWarning: true),
      47 + 118 + homeRelayCertBannerExtent,
    );
  });

  test('the floating date range counts the banner the grid is pushed by', () {
    double pad({bool search = false, required bool warned}) =>
        homeDateRangeTopPad(
            topPadding: 47, searchActive: search, relayWarning: warned);
    expect(pad(warned: false), 47 + 80);
    expect(pad(search: true, warned: false), 47 + 136);
    expect(pad(warned: true) - pad(warned: false), homeRelayCertBannerExtent);
    expect(pad(search: true, warned: true) - pad(search: true, warned: false),
        homeRelayCertBannerExtent);
    // It keeps its distance from where the grid really starts, banner or not.
    for (final warned in [false, true]) {
      expect(
        pad(warned: warned) -
            homeLibraryHeaderExtent(
                topPadding: 47, searchActive: false, relayWarning: warned),
        18,
      );
    }
  });

  testWidgets('the longest warning fits the room the grid leaves for it',
      (tester) async {
    // The narrowest current iPhone, with the header's 20 pt sides.
    await tester.binding.setSurfaceSize(const Size(375, 667));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    // In the phone's dark theme, whose banner is the one the phone shows.
    await tester.pumpWidget(MaterialApp(
      theme: pbPhoneTheme(),
      home: const Scaffold(
        body: Padding(
          padding: EdgeInsets.symmetric(horizontal: 20),
          child: Align(
            alignment: Alignment.topCenter,
            child: RelayCertBanner(text: relayTlsFailureText),
          ),
        ),
      ),
    ));
    final height = tester.getSize(find.byType(RelayCertBanner)).height;
    expect(height + 4, lessThanOrEqualTo(homeRelayCertBannerExtent));
    final text =
        tester.renderObject<RenderParagraph>(find.text(relayTlsFailureText));
    expect(text.didExceedMaxLines, isFalse, reason: 'the warning is cut off');
  });
}
