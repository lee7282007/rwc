import 'dart:io' show CertificateException, TlsException;

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';

// 中转证书到期提醒: what the desktop and the phone say when the relay's
// certificate is about to lapse, has lapsed, or is refused by the phone.
//
// When the relay's certificate expired in October 2026 nothing said so, and
// phones away from home stopped backing up for two days.

/// The node's last check of the relay certificate (`relay_cert` in
/// /api/system/status).
@immutable
class RelayCertInfo {
  const RelayCertInfo({required this.level, this.daysLeft, this.notAfter});

  /// ok, soon, bad or unknown.
  final String level;

  /// Whole days left when the node checked (rounded down).
  final int? daysLeft;

  /// When the certificate runs out (`not_after`, UTC).
  final DateTime? notAfter;

  /// From a /api/system/status body; null when the node reports none (a node
  /// that predates the check).
  static RelayCertInfo? fromStatus(Map<String, dynamic>? status) {
    final raw = status?['relay_cert'];
    if (raw is! Map) return null;
    final level = raw['level'];
    if (level is! String || level.isEmpty) return null;
    final days = raw['days_left'];
    final notAfter = raw['not_after'];
    return RelayCertInfo(
      level: level,
      daysLeft: days is num ? days.toInt() : null,
      notAfter: notAfter is String ? DateTime.tryParse(notAfter) : null,
    );
  }
}

const relayCertBadText = '中转服务器证书已失效，手机不在家时无法备份。';
const relayTlsFailureText = '无法安全连接中转服务器（证书无效或已过期），手机不在家时暂时无法备份。';

/// What to say about a certificate that runs out soon, as of [now].
///
/// Counted from `not_after` when the node sent it, so the text does not go
/// stale between the node's checks (6 h apart). Under a day it counts hours:
/// "today" would be wrong for a certificate that runs out at 08:00 tomorrow.
String relayCertSoonText(RelayCertInfo info, DateTime now) {
  const tail = '过期，过期后手机不在家时无法备份。';
  final notAfter = info.notAfter;
  if (notAfter == null) {
    final days = info.daysLeft;
    // Without the date, 0 days could be anything under 24 hours.
    if (days == null || days < 1) return '中转服务器证书即将$tail';
    return '中转服务器证书将在 $days 天后$tail';
  }
  final left = notAfter.difference(now);
  if (left <= Duration.zero) return relayCertBadText;
  if (left < const Duration(hours: 1)) return '中转服务器证书将在 1 小时内$tail';
  if (left < const Duration(days: 1)) {
    return '中转服务器证书将在 ${left.inHours} 小时后$tail';
  }
  return '中转服务器证书将在 ${left.inDays} 天后$tail';
}

/// The warning for the node's check, or null when there is nothing to warn
/// about: ok, unknown (the Mac may just be offline), or not reported.
String? relayCertWarning(RelayCertInfo? info, {DateTime? now}) {
  switch (info?.level) {
    case 'soon':
      return relayCertSoonText(info!, now ?? DateTime.now());
    case 'bad':
      return relayCertBadText;
  }
  return null;
}

/// The few words the desktop sidebar has room for, for a warning from
/// [relayCertWarning] or [phoneRelayCertBanner].
String relayCertShortLabel(String warning) =>
    warning == relayCertBadText || warning == relayTlsFailureText
        ? '中转证书已失效'
        : '中转证书即将过期';

/// The phone's banner: its own relay requests failing on the certificate
/// first — that is what is stopping it right now — then the node's check.
String? phoneRelayCertBanner({
  required bool relayTlsFailing,
  RelayCertInfo? node,
  DateTime? now,
}) =>
    relayTlsFailing ? relayTlsFailureText : relayCertWarning(node, now: now);

/// Whether [error] is the TLS stack refusing the server's certificate —
/// expired, untrusted, for another name — as opposed to a connection that
/// failed or dropped mid-handshake.
bool isTlsCertificateError(Object? error) {
  if (error == null) return false;
  if (error is DioException) {
    if (error.type == DioExceptionType.badCertificate) return true;
    return isTlsCertificateError(error.error);
  }
  if (error is CertificateException) return true;
  final text = error.toString();
  if (text.contains('CERTIFICATE_VERIFY_FAILED')) return true;
  // HandshakeException is a TlsException; it also covers a connection cut
  // during the handshake, which says nothing about the certificate.
  if (error is TlsException) {
    final lower = text.toLowerCase();
    return lower.contains('certificate') ||
        lower.contains('unknown_ca') ||
        lower.contains('unknown ca');
  }
  return false;
}

/// Tracks whether the phone's requests to the relay are being refused on the
/// certificate, so the home screen can say so instead of failing silently.
///
/// Relay requests are the https ones: LAN (`http://<lan>`) and P2P
/// (`http://127.0.0.1`) never are. Only observes; requests go on as before.
class RelayTlsWatch {
  RelayTlsWatch._();

  /// True from a relay request refused on the certificate until the next
  /// relay request that gets through.
  static final failing = ValueNotifier<bool>(false);

  /// Watch the relay requests [dio] makes.
  static void attach(Dio dio) {
    dio.interceptors.add(InterceptorsWrapper(
      onResponse: (response, handler) {
        if (_isRelay(response.requestOptions)) failing.value = false;
        handler.next(response);
      },
      onError: (e, handler) {
        if (_isRelay(e.requestOptions)) {
          if (isTlsCertificateError(e)) {
            failing.value = true;
          } else if (e.response != null) {
            // An HTTP answer, even an error, came over a good handshake.
            failing.value = false;
          }
        }
        handler.next(e);
      },
    ));
  }

  static bool _isRelay(RequestOptions options) =>
      options.uri.scheme.toLowerCase() == 'https';

  @visibleForTesting
  static void resetForTest() => failing.value = false;
}
