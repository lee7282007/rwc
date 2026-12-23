import 'dart:async';
import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart' show PlatformException;
import 'package:shared_preferences/shared_preferences.dart';

/// Why an asset is not backed up, as stored in the failure ledger.
abstract final class BackupIssueCode {
  /// The phone lacks the free space to export the original.
  static const noSpace = 'no_space';

  /// The original is only in iCloud and has not been downloaded yet.
  static const icloudDownload = 'icloud_download';

  /// iCloud refused or failed the download of the original.
  static const icloudUnavailable = 'icloud_unavailable';

  /// The original could not be exported (timeout, no file, other error).
  static const exportFailed = 'export_failed';

  /// The exported copy is shorter than the original; it was not uploaded.
  static const truncatedExport = 'truncated_export';

  /// The upload broke off without an answer from the node.
  static const network = 'network';

  /// The node's drive has too little space left for this item (a 503
  /// `storage_unavailable` with state `low_space`); other items go on.
  static const nodeNoSpace = 'node_no_space';

  /// The node (or relay) answered the upload with an HTTP error.
  static String http(int status) => 'http_$status';

  /// The status of an `http_<status>` code, or null for any other code.
  static int? httpStatus(String code) =>
      code.startsWith('http_') ? int.tryParse(code.substring(5)) : null;
}

/// One ledger entry: the latest reason an asset failed to back up.
@immutable
class BackupIssue {
  const BackupIssue({
    required this.code,
    this.detail = '',
    this.bytes = 0,
    this.sent,
    this.free,
    required this.firstAt,
    required this.lastAt,
    this.attempts = 1,
  });

  final String code;

  /// Technical detail for the log screen and the sheet's small print.
  final String detail;

  /// Size of the original in bytes, 0 when unknown.
  final int bytes;

  /// Bytes the node had when the upload broke off, when known.
  final int? sent;

  /// Free space on the phone when the pre-flight refused the export.
  final int? free;

  final DateTime firstAt;
  final DateTime lastAt;

  /// How many times this asset has failed since it last succeeded.
  final int attempts;

  Map<String, Object?> toJson() => {
        'code': code,
        'detail': detail,
        'bytes': bytes,
        if (sent != null) 'sent': sent,
        if (free != null) 'free': free,
        'firstAt': firstAt.toUtc().toIso8601String(),
        'lastAt': lastAt.toUtc().toIso8601String(),
        'attempts': attempts,
      };

  /// Null when [json] is not a usable entry.
  static BackupIssue? fromJson(Object? json) {
    if (json is! Map) return null;
    final code = json['code'];
    if (code is! String || code.isEmpty) return null;
    final first = DateTime.tryParse('${json['firstAt']}');
    final last = DateTime.tryParse('${json['lastAt']}');
    if (first == null || last == null) return null;
    int? asInt(Object? v) => v is num ? v.toInt() : null;
    return BackupIssue(
      code: code,
      detail: json['detail'] is String ? json['detail'] as String : '',
      bytes: asInt(json['bytes']) ?? 0,
      sent: asInt(json['sent']),
      free: asInt(json['free']),
      firstAt: first,
      lastAt: last,
      attempts: asInt(json['attempts']) ?? 1,
    );
  }
}

/// Per-asset failure ledger in SharedPreferences ([prefsKey]):
/// assetId -> {code, detail, bytes, firstAt, lastAt, attempts}.
///
/// Every early exit of a backup run records why the asset was not stored, so
/// the grid can say 「未备份：原因」 instead of leaving an unexplained gap in
/// the N/M count. A success clears the entry.
class BackupIssueStore {
  static const prefsKey = 'backup_issues_v1';

  /// Oldest entries are dropped beyond this many, so a run that fails for
  /// every asset (say, a lost credential) cannot grow the prefs file forever.
  static const maxEntries = 1000;

  // Read-modify-write of one prefs value: serialise within the isolate so a
  // drain and a run recording at the same moment don't drop each other's
  // entries.
  static Future<void> _tail = Future<void>.value();

  Future<T> _serial<T>(Future<T> Function() op) {
    final result = _tail.then((_) => op());
    _tail = result.then((_) {}, onError: (_) {});
    return result;
  }

  Future<Map<String, BackupIssue>> load() => _serial(_read);

  Future<Map<String, BackupIssue>> _read() async {
    final prefs = await SharedPreferences.getInstance();
    final raw = prefs.getString(prefsKey);
    if (raw == null || raw.isEmpty) return {};
    try {
      final decoded = jsonDecode(raw);
      if (decoded is! Map) return {};
      final out = <String, BackupIssue>{};
      decoded.forEach((k, v) {
        final issue = BackupIssue.fromJson(v);
        if (k is String && issue != null) out[k] = issue;
      });
      return out;
    } catch (_) {
      return {}; // corrupt: start over rather than fail the run
    }
  }

  Future<void> _write(Map<String, BackupIssue> issues) async {
    final prefs = await SharedPreferences.getInstance();
    if (issues.isEmpty) {
      await prefs.remove(prefsKey);
      return;
    }
    var entries = issues.entries.toList();
    if (entries.length > maxEntries) {
      entries.sort((a, b) => b.value.lastAt.compareTo(a.value.lastAt));
      entries = entries.sublist(0, maxEntries);
    }
    await prefs.setString(
      prefsKey,
      jsonEncode({for (final e in entries) e.key: e.value.toJson()}),
    );
  }

  /// Record that [assetId] failed with [code]. Keeps the first failure time,
  /// bumps the attempt count, and keeps the known size when this failure
  /// doesn't know it.
  Future<BackupIssue> record(
    String assetId, {
    required String code,
    String detail = '',
    int? bytes,
    int? sent,
    int? free,
    DateTime? now,
  }) =>
      _serial(() async {
        final at = (now ?? DateTime.now()).toUtc();
        final issues = await _read();
        final prev = issues[assetId];
        final issue = BackupIssue(
          code: code,
          detail: detail,
          bytes: (bytes != null && bytes > 0) ? bytes : (prev?.bytes ?? 0),
          sent: sent,
          free: free,
          firstAt: prev?.firstAt ?? at,
          lastAt: at,
          attempts: (prev?.attempts ?? 0) + 1,
        );
        issues[assetId] = issue;
        await _write(issues);
        return issue;
      });

  /// Forget [assetIds] (they are backed up now).
  Future<void> clear(Iterable<String> assetIds) {
    final ids = assetIds.toSet();
    return clearWhere(ids.contains);
  }

  /// Forget every entry whose id passes [test].
  Future<void> clearWhere(bool Function(String assetId) test) =>
      _serial(() async {
        final issues = await _read();
        final before = issues.length;
        issues.removeWhere((id, _) => test(id));
        if (issues.length != before) await _write(issues);
      });
}

/// Ledger code for an upload request that failed: `http_<status>` when the
/// node or relay answered, `network` when nothing came back.
String backupIssueCodeForDio(DioException e) {
  final status = e.response?.statusCode;
  return status == null
      ? BackupIssueCode.network
      : BackupIssueCode.http(status);
}

/// Ledger code for an error thrown while exporting an original (or staging
/// it for the native uploader): out of space, iCloud, or a plain failure.
String backupIssueCodeForExportError(Object e) {
  final text = e is PlatformException
      ? '${e.code} ${e.message} ${e.details}'
      : e.toString();
  final lower = text.toLowerCase();
  if (lower
          .contains('nscocoaerrordomain (640)') || // NSFileWriteOutOfSpaceError
      lower.contains('nsposixerrordomain (28)') || // ENOSPC
      lower.contains('phphotoserrordomain (3305)') || // notEnoughSpace
      lower.contains('no space left') ||
      lower.contains('out of space') ||
      lower.contains('disk space') ||
      lower.contains('not enough space')) {
    return BackupIssueCode.noSpace;
  }
  if (lower.contains('phphotoserrordomain (3164)') || // networkAccessRequired
      lower.contains('phphotoserrordomain (3169)') || // networkError
      lower.contains('cloudphotolibraryerrordomain') ||
      lower.contains('icloud')) {
    return BackupIssueCode.icloudUnavailable;
  }
  return BackupIssueCode.exportFailed;
}

/// A native background-upload failure, parsed from the detail string the
/// iOS side stores ("status=0 error=HTTP 404 sent=100663296 size=2012560604").
@immutable
class NativeUploadFailure {
  const NativeUploadFailure({required this.code, this.sent, this.size});
  final String code;
  final int? sent;
  final int? size;
}

NativeUploadFailure parseNativeUploadFailure(String detail) {
  int? field(String name) =>
      int.tryParse(RegExp('$name=(\\d+)').firstMatch(detail)?.group(1) ?? '');
  final status = field('status') ?? 0;
  final sent = field('sent');
  final size = field('size');
  String code;
  if (status > 0) {
    code = BackupIssueCode.http(status);
  } else {
    final http = RegExp(r'HTTP (\d{3})').firstMatch(detail)?.group(1);
    final lower = detail.toLowerCase();
    if (http != null) {
      code = BackupIssueCode.http(int.parse(http));
    } else if (lower.contains('no such file') ||
        lower.contains('doesn’t exist') ||
        lower.contains("doesn't exist") ||
        lower.contains('truncated')) {
      // The staged source vanished or shrank under the uploader.
      code = BackupIssueCode.exportFailed;
    } else if (lower.contains('disk space')) {
      code = BackupIssueCode.noSpace;
    } else {
      code = BackupIssueCode.network;
    }
  }
  return NativeUploadFailure(code: code, sent: sent, size: size);
}
