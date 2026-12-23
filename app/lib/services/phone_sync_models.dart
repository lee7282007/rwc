import 'dart:async';
import 'dart:convert';

import 'package:crypto/crypto.dart';

import 'phone_sync_fingerprint.dart';

/// The two kinds of phone data synced to the node.
enum PhoneDataKind { calendar, contacts }

extension PhoneDataKindX on PhoneDataKind {
  /// URL segment and log tag: 'calendar' / 'contacts'.
  String get pathSegment =>
      this == PhoneDataKind.calendar ? 'calendar' : 'contacts';
}

/// What the system lets the app read.
enum PhoneDataAccess { granted, denied, notDetermined }

/// Runs [work] somewhere else; the default (Isolate.run) moves it off the UI
/// isolate. Isolate.run's tear-off is assignable to this type.
typedef PhoneSyncOffload = Future<R> Function<R>(FutureOr<R> Function() work);

/// Test seam and fallback: runs [work] on the calling isolate.
Future<R> phoneSyncInline<R>(FutureOr<R> Function() work) async => work();

/// One record ready to sync: its key, its fingerprint, the fields sent to
/// /items, and roughly how many bytes of JSON it adds to a batch.
class PhoneSyncItem {
  const PhoneSyncItem({
    required this.key,
    required this.fp,
    required this.fields,
    required this.bytes,
  });

  /// Computes fp and bytes on the calling isolate. Only buildSyncItems (run
  /// through an offload) and tests call it.
  factory PhoneSyncItem.of(Map<String, Object?> fields) {
    final canon = utf8.encode(canonicalJson(Map.of(fields)..remove('fp')));
    return PhoneSyncItem(
      key: fields['key'] as String,
      fp: sha256.convert(canon).toString(),
      fields: fields,
      bytes: canon.length + 80,
    );
  }

  final String key;
  final String fp;

  /// The /items fields without 'fp'.
  final Map<String, Object?> fields;

  /// UTF-8 length of canonicalJson(fields) + 80 (the "fp" member).
  final int bytes;

  Map<String, Object?> manifestEntry() => {'key': key, 'fp': fp};

  Map<String, Object?> toJson() => {...fields, 'fp': fp};
}

/// PhoneSyncItem.of for every record, in order. Pure and synchronous.
List<PhoneSyncItem> buildSyncItems(List<Map<String, Object?>> records) =>
    [for (final r in records) PhoneSyncItem.of(r)];

/// Runs buildSyncItems through [offload]. It is top-level on purpose: the
/// closure then captures only [records], which are plain maps, lists and
/// strings, so they can be sent to another isolate. The result returns by
/// Isolate.exit, without a copy.
Future<List<PhoneSyncItem>> buildSyncItemsOff(
        List<Map<String, Object?>> records, PhoneSyncOffload offload) =>
    offload(() => buildSyncItems(records));

/// What the sync service needs from a phone data source (calendar or contacts).
abstract class PhoneDataReader {
  /// Current access; prompts the system dialog only when [prompt] and not yet
  /// asked.
  Future<PhoneDataAccess> access({required bool prompt});

  /// Every record as a plain map (the /items fields without 'fp'; each has
  /// 'key'), deduped by key. The plugin calls stay on the UI isolate
  /// (platform channels); fingerprinting is not done here. Throws on read
  /// errors (the caller skips this kind).
  Future<List<Map<String, Object?>>> readAll();

  Future<void> openSettings();
}

String _two(int n) => n.toString().padLeft(2, '0');

String _four(int n) => n.toString().padLeft(4, '0');

/// UTC instant as "YYYY-MM-DDTHH:MM:SSZ" (seconds, no millis).
String utcStamp(DateTime d) {
  final u = d.toUtc();
  return '${_four(u.year)}-${_two(u.month)}-${_two(u.day)}'
      'T${_two(u.hour)}:${_two(u.minute)}:${_two(u.second)}Z';
}

/// Local calendar date of [d] as "YYYY-MM-DD".
String ymd(DateTime d) {
  final l = d.toLocal();
  return '${_four(l.year)}-${_two(l.month)}-${_two(l.day)}';
}
