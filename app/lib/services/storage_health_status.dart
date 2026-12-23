import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';

import 'relay_cert_status.dart';

// 移动硬盘状态提醒: what the desktop and the phone say when the node's data
// drive (or its second copy) is read-only, cannot be written, is gone or is
// full, so that backup never stops without a word.
//
// On 2026-10-08 macOS remounted the data drive read-only, and for hours no
// photo could be stored while every status still said the drive was fine.
//
// No dart:io here: the desktop passes its OS in, and the phone has no folder
// path to name.

/// The node's last check of its data drive (`storage` in /api/system/status).
@immutable
class StorageHealthInfo {
  const StorageHealthInfo({
    required this.state,
    this.freeBytes,
    this.secondaryState,
  });

  /// unknown, ok, low_space, full, missing, read_only, unwritable or
  /// stuck (a look at the drive did not come back).
  final String state;

  /// Free space on the data folder's volume at the last check.
  final int? freeBytes;

  /// The second copy's folder, in the same states; null when it is off.
  final String? secondaryState;

  /// From a /api/system/status body; null when it has no usable "storage"
  /// (a node that predates the check): not a Map, or state not a non-empty
  /// String.
  static StorageHealthInfo? fromStatus(Map<String, dynamic>? status) {
    final raw = status?['storage'];
    if (raw is! Map) return null;
    final state = raw['state'];
    if (state is! String || state.isEmpty) return null;
    final free = raw['free_bytes'];
    final secondary = raw['secondary_state'];
    return StorageHealthInfo(
      state: state,
      freeBytes: free is num ? free.toInt() : null,
      secondaryState:
          secondary is String && secondary.isNotEmpty ? secondary : null,
    );
  }
}

/// The states in which the node refuses backups.
const storageBlockingStates = {
  'missing',
  'read_only',
  'unwritable',
  'full',
  'stuck',
};

bool storageBlocks(String? state) => storageBlockingStates.contains(state);

/// The OS the desktop runs on, for the repair steps it names.
enum DesktopOs { macos, windows, other }

/// Where the data folder lives, for the wording.
@immutable
class DataFolderPlace {
  const DataFolderPlace({
    required this.subject,
    required this.short,
    required this.external,
  });

  /// 移动硬盘“My Passport” / 移动硬盘（E:） / 移动硬盘 / 备份位置
  final String subject;

  /// 移动硬盘 / 备份位置
  final String short;

  /// On a drive that can be unplugged, as far as the path tells.
  final bool external;
}

const _drive = '移动硬盘';
const _ownDisk = '备份位置';

final _windowsDrive = RegExp(r'^([A-Za-z]):[\\/]');

/// Where [dataDir] (from /api/config, never from the public status) lives on
/// [os]. A folder not read yet is taken to be a 移动硬盘.
DataFolderPlace dataFolderPlaceOf(String? dataDir, DesktopOs os) {
  const drive = DataFolderPlace(subject: _drive, short: _drive, external: true);
  const ownDisk =
      DataFolderPlace(subject: _ownDisk, short: _ownDisk, external: false);
  if (dataDir == null || dataDir.isEmpty) return drive;
  switch (os) {
    case DesktopOs.macos:
      const volumes = '/Volumes/';
      if (!dataDir.startsWith(volumes)) return ownDisk;
      final name = dataDir.substring(volumes.length).split('/').first;
      if (name.isEmpty) return ownDisk;
      return DataFolderPlace(
          subject: '$_drive“$name”', short: _drive, external: true);
    case DesktopOs.windows:
      final letter = _windowsDrive.firstMatch(dataDir)?.group(1);
      if (letter == null || letter.toUpperCase() == 'C') return ownDisk;
      return DataFolderPlace(
          subject: '$_drive（$letter:）', short: _drive, external: true);
    case DesktopOs.other:
      const removable = ['/media/', '/mnt/', '/run/media/'];
      return removable.any(dataDir.startsWith) ? drive : ownDisk;
  }
}

// The repair steps, by the column they come from.
enum _FixColumn { mac, win, neutral }

String _fixFor(String state, _FixColumn column, bool external) {
  switch (state) {
    case 'read_only':
      return switch (column) {
        _FixColumn.mac => '请在“磁盘工具”里对它运行“急救”，再推出并重新插上。',
        _FixColumn.win => '请在“此电脑”里右键它，选“属性 → 工具 → 检查”，再安全弹出并重新插上。',
        _FixColumn.neutral => '请检查这块硬盘，修好后会自动继续。',
      };
    case 'unwritable':
      return switch (column) {
        _FixColumn.mac => '请确认硬盘接好、这台电脑有写入权限；也可在“磁盘工具”里对它运行“急救”，再推出并重新插上。',
        _FixColumn.win => '请确认硬盘接好、这台电脑有写入权限；也可在“此电脑”里右键它，选“属性 → 工具 → 检查”。',
        _FixColumn.neutral => '请确认这台电脑有写入权限，修好后会自动继续。',
      };
    case 'stuck':
      return switch (column) {
        _FixColumn.mac => '请推出并重新插上它；推不出来就重启这台电脑。',
        _FixColumn.win => '请安全弹出并重新插上它；弹不出来就重启这台电脑。',
        _FixColumn.neutral => '请重新插上它，或重启这台电脑，恢复后会自动继续。',
      };
    case 'missing':
      return column == _FixColumn.neutral && !external
          ? '请确认文件夹还在，或在“设置”里重新选择备份位置。'
          : '接上后会自动继续。';
    case 'full':
      return column == _FixColumn.neutral && !external
          ? '请清理空间，腾出空间后会自动继续。'
          : '请清理空间或换一块更大的硬盘，腾出空间后会自动继续。';
    case 'low_space':
      return column == _FixColumn.neutral && !external
          ? '请清理空间。'
          : '请清理空间或换一块更大的硬盘。';
  }
  throw ArgumentError.value(state, 'state');
}

String? _blockingProblem(String state, bool external) => switch (state) {
      'read_only' => '变成只读了',
      'unwritable' => '写不进去',
      'missing' => external ? '未连接' : '找不到了',
      'full' => '空间已满',
      'stuck' => '没有响应',
      _ => null,
    };

/// The desktop's full warning about the data drive (设置 banner, sidebar
/// tooltip); null for ok, unknown, any other state, or no [info].
String? desktopStorageWarning(
  StorageHealthInfo? info, {
  String? dataDir,
  DesktopOs os = DesktopOs.macos,
}) {
  if (info == null) return null;
  final state = info.state;
  final place = dataFolderPlaceOf(dataDir, os);
  final column = !place.external
      ? _FixColumn.neutral
      : switch (os) {
          DesktopOs.macos => _FixColumn.mac,
          DesktopOs.windows => _FixColumn.win,
          DesktopOs.other => _FixColumn.neutral,
        };
  final subject = place.subject;
  if (state == 'low_space') {
    final fix = _fixFor(state, column, place.external);
    final free = info.freeBytes;
    if (free == null || free <= 0) return '$subject空间不足，用完后备份会暂停。$fix';
    return '$subject空间不足，只剩 ${storageGiB(free)}，用完后备份会暂停。$fix';
  }
  final problem = _blockingProblem(state, place.external);
  if (problem == null) return null;
  return '$subject$problem，备份已暂停。${_fixFor(state, column, place.external)}';
}

/// The few words the desktop sidebar has room for; '' for a state with no
/// warning.
String desktopStorageShortLabel(
  String state, {
  String? dataDir,
  DesktopOs os = DesktopOs.macos,
}) {
  final place = dataFolderPlaceOf(dataDir, os);
  final words = switch (state) {
    'read_only' => '只读',
    'unwritable' => '写不进去',
    'missing' => place.external ? '未连接' : '找不到了',
    'full' => '已满',
    'stuck' => '没有响应',
    'low_space' => '空间不足',
    _ => null,
  };
  return words == null ? '' : '${place.short}$words';
}

/// What 设置 says under 二级备份 about the second copy's folder; null when
/// [info] is null, the data drive itself stops backup (its warning says
/// enough), or the second copy is off, ok or unchecked.
String? desktopSecondaryStorageNote(StorageHealthInfo? info) {
  if (info == null || storageBlocks(info.state)) return null;
  return switch (info.secondaryState) {
    'missing' => '二级备份的位置找不到了（硬盘未连接？），副本暂停更新，接上后会自动补齐。',
    'read_only' => '二级备份的位置变成只读了，副本暂停更新，修好后会自动补齐。',
    'unwritable' => '二级备份的位置写不进去，副本暂停更新，修好后会自动补齐。',
    'full' => '二级备份的位置空间已满，副本暂停更新，腾出空间后会自动补齐。',
    'stuck' => '二级备份的位置没有响应，副本暂停更新，恢复后会自动补齐。',
    'low_space' => '二级备份的位置空间不足，副本可能很快存不下。',
    _ => null,
  };
}

/// The 导入 card's line for a folder import the data drive stopped; null
/// unless [importStatus] is not running and its storage_state blocks.
String? desktopImportStoppedLine(
  Map<String, dynamic>? importStatus, {
  String? dataDir,
  DesktopOs os = DesktopOs.macos,
}) {
  if (importStatus == null || importStatus['running'] == true) return null;
  final state = importStatus['storage_state'];
  if (state is! String || !storageBlocks(state)) return null;
  int count(String key) {
    final v = importStatus[key];
    return v is num ? v.toInt() : 0;
  }

  final label = desktopStorageShortLabel(state, dataDir: dataDir, os: os);
  return '导入已停止:已导入 ${count('imported')},跳过重复 ${count('skipped')}。'
      '$label,修好后再导入一次,已导入的会自动跳过。';
}

/// Bytes as GiB with one decimal, the way the warnings count free space.
String storageGiB(int bytes) => '${(bytes / (1 << 30)).toStringAsFixed(1)} GB';

/// The phone's banner about the node's drive; null for ok, unknown, any
/// other state, or none. The phone has no folder path: it says 移动硬盘.
String? phoneStorageWarning(String? state) => switch (state) {
      'read_only' => '电脑上的移动硬盘变成只读了，备份已暂停，修好后自动继续。',
      'unwritable' => '电脑上的移动硬盘写不进去，备份已暂停，修好后自动继续。',
      'missing' => '电脑上的移动硬盘未连接，备份已暂停，接上后自动继续。',
      'full' => '电脑上的移动硬盘空间已满，备份已暂停，腾出空间后自动继续。',
      'stuck' => '电脑上的移动硬盘没有响应，备份已暂停，恢复后自动继续。',
      'low_space' => '电脑上的移动硬盘空间不足，用完后备份会暂停。',
      _ => null,
    };

/// The one warning the phone's home header has room for, in this order:
/// the node's drive blocking backup; the relay (phoneRelayCertBanner:
/// refused handshakes, then the node's certificate check); the drive low on
/// space.
String? phoneNodeWarning({
  String? storageState,
  required bool relayTlsFailing,
  RelayCertInfo? relayCert,
  DateTime? now,
}) {
  if (storageBlocks(storageState)) return phoneStorageWarning(storageState);
  final relay = phoneRelayCertBanner(
      relayTlsFailing: relayTlsFailing, node: relayCert, now: now);
  if (relay != null) return relay;
  return storageState == 'low_space' ? phoneStorageWarning(storageState) : null;
}

/// The state of a node refusal (contract 1.3): a DioException whose response
/// is 503 with a Map body `{"code": "storage_unavailable", "state": <String>}`;
/// else null.
String? storageStateOfError(Object? error) {
  if (error is! DioException) return null;
  final response = error.response;
  if (response?.statusCode != 503) return null;
  final body = response?.data;
  if (body is! Map || body['code'] != 'storage_unavailable') return null;
  final state = body['state'];
  return state is String && state.isNotEmpty ? state : null;
}

/// The selected node's latest word on its data drive, from its status or from
/// an upload it refused. Shared like RelayTlsWatch so the home screen, the
/// backup run and the Android task bridge agree.
class NodeStorageWatch {
  NodeStorageWatch._();

  static final state = ValueNotifier<String?>(null);

  static bool get blocking => storageBlocks(state.value);

  static void fromStatus(Map<String, dynamic>? status) =>
      state.value = StorageHealthInfo.fromStatus(status)?.state;

  static void refused(String s) => state.value = s;

  /// Another node was selected: its drive is a different one.
  static void reset() => state.value = null;

  @visibleForTesting
  static void resetForTest() => reset();
}
