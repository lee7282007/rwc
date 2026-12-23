import 'dart:isolate';

import 'package:flutter/foundation.dart' show ValueNotifier;

import 'app_logger.dart';
import 'calendar_reader.dart';
import 'contacts_reader.dart';
import 'phone_sync_client.dart';
import 'phone_sync_models.dart';
import 'phone_sync_settings.dart';

/// Most items in one upload (the node refuses more than 500).
const phoneSyncBatchSize = 500;

/// Soft cap on one items batch's JSON, so an avatar-heavy batch never nears
/// the node's 32 MiB wire / 64 MiB plain caps or the 2-min send timeout.
const phoneSyncBatchMaxBytes = 4 << 20;

/// Splits [items] into upload batches, keeping their order. A batch closes
/// when adding the next item would make it more than [maxItems] items or more
/// than [maxBytes] of summed PhoneSyncItem.bytes. An item larger than
/// maxBytes goes alone.
List<List<PhoneSyncItem>> phoneSyncBatches(List<PhoneSyncItem> items,
    {int maxItems = phoneSyncBatchSize,
    int maxBytes = phoneSyncBatchMaxBytes}) {
  final batches = <List<PhoneSyncItem>>[];
  var batch = <PhoneSyncItem>[];
  var bytes = 0;
  for (final item in items) {
    if (batch.isNotEmpty &&
        (batch.length >= maxItems || bytes + item.bytes > maxBytes)) {
      batches.add(batch);
      batch = <PhoneSyncItem>[];
      bytes = 0;
    }
    batch.add(item);
    bytes += item.bytes;
  }
  if (batch.isNotEmpty) batches.add(batch);
  return batches;
}

/// Backs up the phone's calendar and address book to the storage node: reads
/// every record, sends the node a manifest of keys and fingerprints, then
/// uploads only what the node asks for. Foreground only; HomeScreen calls it
/// on launch and resume, and 我的 → 立即同步 calls it directly.
class PhoneSyncService {
  PhoneSyncService({
    PhoneDataReader? calendar,
    PhoneDataReader? contacts,
    this.settings = const PhoneSyncSettings(),
    PhoneSyncClientFactory? clientFor,
    DateTime Function()? now,
    PhoneSyncOffload? offload,
  })  : _calendar = calendar ?? CalendarReader(),
        _contacts = contacts ?? ContactsReader(),
        _offload = offload ?? Isolate.run,
        _clientFor = clientFor ??
            ((url, id) => PhoneSyncClient(url, deviceId: id, offload: offload)),
        _now = now ?? DateTime.now;

  static final PhoneSyncService instance = PhoneSyncService();

  final PhoneDataReader _calendar;
  final PhoneDataReader _contacts;
  final PhoneSyncOffload _offload;
  final PhoneSyncClientFactory _clientFor;
  final DateTime Function() _now;
  final PhoneSyncSettings settings;

  /// Bumped after every status change, so the settings card can reload.
  final ValueNotifier<int> revision = ValueNotifier(0);

  final Set<PhoneDataKind> _running = {};

  PhoneDataReader readerFor(PhoneDataKind kind) =>
      kind == PhoneDataKind.calendar ? _calendar : _contacts;

  bool isRunning(PhoneDataKind kind) => _running.contains(kind);

  /// Launch/resume: each enabled kind whose throttle allows it, calendar then
  /// contacts.
  Future<void> syncIfDue(String baseUrl, {required String? deviceId}) =>
      _syncAll(baseUrl, deviceId: deviceId, force: false);

  /// 设置 → 立即同步: every enabled kind, ignoring the throttle.
  Future<void> syncNow(String baseUrl, {required String? deviceId}) =>
      _syncAll(baseUrl, deviceId: deviceId, force: true);

  Future<void> _syncAll(String baseUrl,
      {required String? deviceId, required bool force}) async {
    for (final kind in PhoneDataKind.values) {
      // One failing kind never stops the other.
      try {
        await syncKind(kind, baseUrl, deviceId: deviceId, force: force);
      } catch (e) {
        appLog(kind.pathSegment, 'sync failed: $e');
      }
    }
  }

  Future<PhoneSyncStatus> syncKind(PhoneDataKind kind, String baseUrl,
      {required String? deviceId, bool force = false}) async {
    // Claimed before the first await, so two triggers firing together (the
    // iOS resume chain and a re-resolved URL) can't both start a run.
    if (!_running.add(kind)) return settings.status(kind);
    var started = false;
    try {
      if (!await settings.isEnabled(kind)) return await settings.status(kind);
      final st = await settings.status(kind);
      if (!force && !phoneSyncDue(st, _now(), baseUrl: baseUrl)) return st;
      final tag = kind.pathSegment;
      if (deviceId == null || deviceId.isEmpty) {
        appLog(tag, 'sync skipped: no device id yet');
        return st;
      }
      started = true;
      final attempt = _now();
      await settings.saveStatus(kind, st.copyWith(lastAttemptAt: attempt));
      revision.value++;
      return await _run(kind, baseUrl, deviceId, st, attempt);
    } finally {
      _running.remove(kind);
      if (started) revision.value++;
    }
  }

  Future<PhoneSyncStatus> _run(PhoneDataKind kind, String baseUrl,
      String deviceId, PhoneSyncStatus st, DateTime attempt) async {
    final tag = kind.pathSegment;
    final reader = readerFor(kind);
    final List<PhoneSyncItem> items;
    try {
      final access = await reader.access(prompt: false);
      if (access != PhoneDataAccess.granted) {
        appLog(tag, 'sync skipped: access $access');
        return _save(kind,
            st.copyWith(lastAttemptAt: attempt, error: PhoneSyncError.denied));
      }
      // Plugin calls stay on this isolate; fingerprints run in the offload.
      final records = await reader.readAll();
      items = await buildSyncItemsOff(records, _offload);
    } catch (e) {
      appLog(tag, 'read failed: $e');
      return _save(
          kind,
          st.copyWith(
              lastAttemptAt: attempt, error: PhoneSyncError.readFailed));
    }
    try {
      final client = _clientFor(baseUrl, deviceId);
      final reply = await client.postManifest(kind, items);
      final need = reply.need.toSet();
      final toSend = items.where((i) => need.contains(i.key)).toList();
      final batches = phoneSyncBatches(toSend);
      for (final batch in batches) {
        final r = await client.postItems(kind, batch);
        if (r.rejected.isNotEmpty) {
          appLog(tag,
              'node rejected ${r.rejected.length}: ${r.rejected.take(5).join(', ')}');
        }
      }
      appLog(
          tag,
          'synced ${items.length}: sent ${toSend.length} in ${batches.length} '
          'batches (node had ${reply.total}, newly deleted ${reply.deleted})');
      return _save(
          kind,
          PhoneSyncStatus(
              lastSuccessAt: _now(),
              lastAttemptAt: attempt,
              count: items.length));
    } on PhoneSyncException catch (e) {
      appLog(
          tag, 'sync failed: ${e.code} status=${e.status} ${e.detail ?? ''}');
      return _save(kind, st.copyWith(lastAttemptAt: attempt, error: e.code));
    } catch (e) {
      appLog(tag, 'sync failed: $e');
      return _save(kind,
          st.copyWith(lastAttemptAt: attempt, error: PhoneSyncError.server));
    }
  }

  Future<PhoneSyncStatus> _save(PhoneDataKind kind, PhoneSyncStatus s) async {
    await settings.saveStatus(kind, s);
    return s;
  }

  /// Toggle on: prompts for access, saves enabled=true either way, and records
  /// `denied` or clears it.
  Future<PhoneDataAccess> enable(PhoneDataKind kind) async {
    final access = await readerFor(kind).access(prompt: true);
    await settings.setEnabled(kind, true);
    final st = await settings.status(kind);
    if (access != PhoneDataAccess.granted) {
      await settings.saveStatus(
          kind, st.copyWith(error: PhoneSyncError.denied));
    } else if (st.error == PhoneSyncError.denied) {
      await settings.saveStatus(kind, st.copyWith(clearError: true));
    }
    revision.value++;
    return access;
  }

  /// Toggle off: saves enabled=false; node data and last status stay.
  Future<void> disable(PhoneDataKind kind) async {
    await settings.setEnabled(kind, false);
    revision.value++;
  }

  Future<void> openSettings(PhoneDataKind kind) =>
      readerFor(kind).openSettings();
}
