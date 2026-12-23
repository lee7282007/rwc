import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/services/backup_issue_store.dart';
import 'package:rwc_app/services/relay_cert_status.dart';
import 'package:rwc_app/services/storage_health_status.dart';
import 'package:rwc_app/widgets/backup_issue_views.dart';

// The drive of 2026-10-08, and its volume's free space that evening.
const _passport = '/Volumes/My Passport/rwc';
const _free = 19864223744; // 18.5 GB

const _states = [
  'read_only',
  'unwritable',
  'missing',
  'full',
  'stuck',
  'low_space',
];

StorageHealthInfo _info(String state, {int? free, String? secondary}) =>
    StorageHealthInfo(state: state, freeBytes: free, secondaryState: secondary);

/// Contract 1.6, the fix columns, by state: mac, win, neutral external,
/// neutral on the computer's own disk.
const _fix = {
  'read_only': [
    '请在“磁盘工具”里对它运行“急救”，再推出并重新插上。',
    '请在“此电脑”里右键它，选“属性 → 工具 → 检查”，再安全弹出并重新插上。',
    '请检查这块硬盘，修好后会自动继续。',
    '请检查这块硬盘，修好后会自动继续。',
  ],
  'unwritable': [
    '请确认硬盘接好、这台电脑有写入权限；也可在“磁盘工具”里对它运行“急救”，再推出并重新插上。',
    '请确认硬盘接好、这台电脑有写入权限；也可在“此电脑”里右键它，选“属性 → 工具 → 检查”。',
    '请确认这台电脑有写入权限，修好后会自动继续。',
    '请确认这台电脑有写入权限，修好后会自动继续。',
  ],
  'missing': [
    '接上后会自动继续。',
    '接上后会自动继续。',
    '接上后会自动继续。',
    '请确认文件夹还在，或在“设置”里重新选择备份位置。',
  ],
  'full': [
    '请清理空间或换一块更大的硬盘，腾出空间后会自动继续。',
    '请清理空间或换一块更大的硬盘，腾出空间后会自动继续。',
    '请清理空间或换一块更大的硬盘，腾出空间后会自动继续。',
    '请清理空间，腾出空间后会自动继续。',
  ],
  'stuck': [
    '请推出并重新插上它；推不出来就重启这台电脑。',
    '请安全弹出并重新插上它；弹不出来就重启这台电脑。',
    '请重新插上它，或重启这台电脑，恢复后会自动继续。',
    '请重新插上它，或重启这台电脑，恢复后会自动继续。',
  ],
  'low_space': [
    '请清理空间或换一块更大的硬盘。',
    '请清理空间或换一块更大的硬盘。',
    '请清理空间或换一块更大的硬盘。',
    '请清理空间。',
  ],
};

/// Contract 1.6, the problem words of a blocking state, external or not.
String _problem(String state, bool external) => switch (state) {
      'read_only' => '变成只读了',
      'unwritable' => '写不进去',
      'missing' => external ? '未连接' : '找不到了',
      'full' => '空间已满',
      'stuck' => '没有响应',
      _ => throw ArgumentError(state),
    };

BackupIssue _issue(String code, {int bytes = 0}) => BackupIssue(
      code: code,
      bytes: bytes,
      firstAt: DateTime.utc(2026, 10, 8, 23, 37),
      lastAt: DateTime.utc(2026, 10, 8, 23, 52),
    );

DioException _refusal(int status, Object? body) {
  final options = RequestOptions(path: '/api/photos/upload');
  return DioException(
    requestOptions: options,
    type: DioExceptionType.badResponse,
    response: Response(requestOptions: options, statusCode: status, data: body),
  );
}

void main() {
  group('StorageHealthInfo.fromStatus', () {
    test('is null when the node says nothing usable about its drive', () {
      expect(StorageHealthInfo.fromStatus(null), isNull);
      expect(StorageHealthInfo.fromStatus({'disk_free': 1}), isNull);
      expect(StorageHealthInfo.fromStatus({'storage': 'read_only'}), isNull);
      expect(
          StorageHealthInfo.fromStatus({
            'storage': {'state': ''}
          }),
          isNull);
      expect(
          StorageHealthInfo.fromStatus({
            'storage': {'state': 3}
          }),
          isNull);
    });

    test('reads the whole object', () {
      final info = StorageHealthInfo.fromStatus({
        'storage_available': false,
        'storage': {
          'state': 'read_only',
          'free_bytes': 1438110711808,
          'since': '2026-10-08T23:37:30Z',
          'checked_at': '2026-10-08T23:52:30Z',
          'secondary_state': 'missing',
        },
      })!;
      expect(info.state, 'read_only');
      expect(info.freeBytes, 1438110711808);
      expect(info.secondaryState, 'missing');
    });

    test('takes free_bytes sent as a double, and leaves out what is absent',
        () {
      final info = StorageHealthInfo.fromStatus({
        'storage': {'state': 'low_space', 'free_bytes': 19864223744.0},
      })!;
      expect(info.freeBytes, _free);
      expect(info.secondaryState, isNull);
      final bare = StorageHealthInfo.fromStatus({
        'storage': {'state': 'ok'},
      })!;
      expect(bare.freeBytes, isNull);
      expect(bare.secondaryState, isNull);
    });
  });

  test('the five states that stop backup, and only those', () {
    for (final s in ['missing', 'read_only', 'unwritable', 'full', 'stuck']) {
      expect(storageBlocks(s), isTrue, reason: s);
    }
    for (final s in ['ok', 'low_space', 'unknown', null]) {
      expect(storageBlocks(s), isFalse, reason: '$s');
    }
  });

  group('dataFolderPlaceOf', () {
    void expectPlace(String? dir, DesktopOs os, String subject, String short,
        bool external) {
      final place = dataFolderPlaceOf(dir, os);
      expect(place.subject, subject, reason: '$os $dir');
      expect(place.short, short, reason: '$os $dir');
      expect(place.external, external, reason: '$os $dir');
    }

    test('macOS: a drive under /Volumes is named, the Mac\'s own disk is not',
        () {
      expectPlace(
          _passport, DesktopOs.macos, '移动硬盘“My Passport”', '移动硬盘', true);
      expectPlace('/Volumes/My Passport', DesktopOs.macos, '移动硬盘“My Passport”',
          '移动硬盘', true);
      expectPlace('/Users/alice/data', DesktopOs.macos, '备份位置', '备份位置', false);
    });

    test('Windows: a drive other than C: is named by its letter as written',
        () {
      expectPlace(r'E:\rwc', DesktopOs.windows, '移动硬盘（E:）', '移动硬盘', true);
      expectPlace('e:/x', DesktopOs.windows, '移动硬盘（e:）', '移动硬盘', true);
      expectPlace(r'C:\data', DesktopOs.windows, '备份位置', '备份位置', false);
      expectPlace('c:/data', DesktopOs.windows, '备份位置', '备份位置', false);
      expectPlace(r'\\nas\share', DesktopOs.windows, '备份位置', '备份位置', false);
    });

    test('Linux: removable mounts are a 移动硬盘, the rest is not', () {
      for (final dir in ['/media/pi/usb/rwc', '/mnt/usb', '/run/media/u/x']) {
        expectPlace(dir, DesktopOs.other, '移动硬盘', '移动硬盘', true);
      }
      expectPlace('/home/pi/data', DesktopOs.other, '备份位置', '备份位置', false);
    });

    test('a folder not read yet is a 移动硬盘 on every OS', () {
      for (final os in DesktopOs.values) {
        for (final dir in [null, '']) {
          expectPlace(dir, os, '移动硬盘', '移动硬盘', true);
        }
      }
    });
  });

  group('desktopStorageWarning', () {
    test('the 1.6 examples, exactly', () {
      expect(
        desktopStorageWarning(_info('read_only'),
            dataDir: _passport, os: DesktopOs.macos),
        '移动硬盘“My Passport”变成只读了，备份已暂停。请在“磁盘工具”里对它运行“急救”，再推出并重新插上。',
      );
      expect(
        desktopStorageWarning(_info('read_only'),
            dataDir: r'E:\rwc', os: DesktopOs.windows),
        '移动硬盘（E:）变成只读了，备份已暂停。请在“此电脑”里右键它，选“属性 → 工具 → 检查”，再安全弹出并重新插上。',
      );
      expect(
        desktopStorageWarning(_info('missing'), os: DesktopOs.macos),
        '移动硬盘未连接，备份已暂停。接上后会自动继续。',
      );
      expect(
        desktopStorageWarning(_info('missing'),
            dataDir: '/Users/alice/RWC', os: DesktopOs.macos),
        '备份位置找不到了，备份已暂停。请确认文件夹还在，或在“设置”里重新选择备份位置。',
      );
      expect(
        desktopStorageWarning(_info('read_only'),
            dataDir: '/media/pi/usb/rwc', os: DesktopOs.other),
        '移动硬盘变成只读了，备份已暂停。请检查这块硬盘，修好后会自动继续。',
      );
      expect(
        desktopStorageWarning(_info('low_space', free: _free),
            dataDir: _passport, os: DesktopOs.macos),
        '移动硬盘“My Passport”空间不足，只剩 18.5 GB，用完后备份会暂停。请清理空间或换一块更大的硬盘。',
      );
    });

    test('every state, on every OS, for every kind of folder', () {
      // (os, folder, subject, fix column)
      const cases = [
        (DesktopOs.macos, _passport, '移动硬盘“My Passport”', 0, true),
        (DesktopOs.macos, null, '移动硬盘', 0, true),
        (DesktopOs.macos, '/Users/alice/RWC', '备份位置', 3, false),
        (DesktopOs.windows, r'E:\rwc', '移动硬盘（E:）', 1, true),
        (DesktopOs.windows, null, '移动硬盘', 1, true),
        (DesktopOs.windows, r'C:\RWC', '备份位置', 3, false),
        (DesktopOs.other, '/media/pi/usb/rwc', '移动硬盘', 2, true),
        (DesktopOs.other, null, '移动硬盘', 2, true),
        (DesktopOs.other, '/home/pi/rwc', '备份位置', 3, false),
      ];
      for (final (os, dir, subject, column, external) in cases) {
        for (final state in _states) {
          final fix = _fix[state]![column];
          final want = state == 'low_space'
              ? '$subject空间不足，只剩 18.5 GB，用完后备份会暂停。$fix'
              : '$subject${_problem(state, external)}，备份已暂停。$fix';
          expect(
            desktopStorageWarning(_info(state, free: _free),
                dataDir: dir, os: os),
            want,
            reason: '$state $os $dir',
          );
        }
      }
    });

    test('low space without a free count leaves the number out', () {
      const want = '移动硬盘“My Passport”空间不足，用完后备份会暂停。请清理空间或换一块更大的硬盘。';
      expect(
          desktopStorageWarning(_info('low_space'),
              dataDir: _passport, os: DesktopOs.macos),
          want);
      expect(
          desktopStorageWarning(_info('low_space', free: 0),
              dataDir: _passport, os: DesktopOs.macos),
          want);
    });

    test('nothing to say when the drive is fine, unchecked or unheard of', () {
      for (final s in ['ok', 'unknown', 'bogus']) {
        expect(desktopStorageWarning(_info(s), dataDir: _passport), isNull,
            reason: s);
      }
      expect(desktopStorageWarning(null, dataDir: _passport), isNull);
    });
  });

  test('desktopStorageShortLabel', () {
    const want = {
      'read_only': '移动硬盘只读',
      'unwritable': '移动硬盘写不进去',
      'missing': '移动硬盘未连接',
      'full': '移动硬盘已满',
      'stuck': '移动硬盘没有响应',
      'low_space': '移动硬盘空间不足',
    };
    for (final MapEntry(key: state, value: label) in want.entries) {
      expect(desktopStorageShortLabel(state, dataDir: _passport), label);
      expect(desktopStorageShortLabel(state), label);
    }
    expect(
        desktopStorageShortLabel('missing',
            dataDir: '/Users/alice/RWC', os: DesktopOs.macos),
        '备份位置找不到了');
    expect(
        desktopStorageShortLabel('read_only',
            dataDir: r'E:\rwc', os: DesktopOs.windows),
        '移动硬盘只读');
    for (final s in ['ok', 'unknown', 'bogus']) {
      expect(desktopStorageShortLabel(s, dataDir: _passport), '', reason: s);
    }
  });

  group('desktopSecondaryStorageNote', () {
    test('says what is wrong with the second copy while the data drive is ok',
        () {
      const want = {
        'missing': '二级备份的位置找不到了（硬盘未连接？），副本暂停更新，接上后会自动补齐。',
        'read_only': '二级备份的位置变成只读了，副本暂停更新，修好后会自动补齐。',
        'unwritable': '二级备份的位置写不进去，副本暂停更新，修好后会自动补齐。',
        'full': '二级备份的位置空间已满，副本暂停更新，腾出空间后会自动补齐。',
        'low_space': '二级备份的位置空间不足，副本可能很快存不下。',
      };
      for (final MapEntry(key: state, value: note) in want.entries) {
        expect(desktopSecondaryStorageNote(_info('ok', secondary: state)), note,
            reason: state);
        // A warning about the data drive's space does not hide it.
        expect(
            desktopSecondaryStorageNote(_info('low_space', secondary: state)),
            note,
            reason: state);
      }
    });

    test('says nothing when the data drive itself stops backup, or all is well',
        () {
      expect(
          desktopSecondaryStorageNote(
              _info('read_only', secondary: 'read_only')),
          isNull);
      expect(desktopSecondaryStorageNote(_info('ok')), isNull);
      expect(desktopSecondaryStorageNote(_info('ok', secondary: 'ok')), isNull);
      expect(desktopSecondaryStorageNote(_info('ok', secondary: 'unknown')),
          isNull);
      expect(desktopSecondaryStorageNote(null), isNull);
    });
  });

  group('desktopImportStoppedLine', () {
    Map<String, dynamic> stopped([Map<String, dynamic> over = const {}]) => {
          'running': false,
          'total': 15,
          'imported': 12,
          'skipped': 3,
          'failed': 0,
          'storage_state': 'read_only',
          'error': 'storage unavailable: backup drive is read-only',
          ...over,
        };

    test('the 1.6 example', () {
      expect(
        desktopImportStoppedLine(stopped(),
            dataDir: _passport, os: DesktopOs.macos),
        '导入已停止:已导入 12,跳过重复 3。移动硬盘只读,修好后再导入一次,已导入的会自动跳过。',
      );
      expect(
        desktopImportStoppedLine(stopped({'storage_state': 'missing'}),
            dataDir: '/Users/alice/RWC', os: DesktopOs.macos),
        '导入已停止:已导入 12,跳过重复 3。备份位置找不到了,修好后再导入一次,已导入的会自动跳过。',
      );
    });

    test('is null unless a stopped import names a blocking drive', () {
      expect(desktopImportStoppedLine(stopped({'running': true})), isNull);
      expect(desktopImportStoppedLine(stopped({'storage_state': ''})), isNull);
      expect(desktopImportStoppedLine(stopped({'storage_state': 'low_space'})),
          isNull);
      expect(
          desktopImportStoppedLine(stopped()..remove('storage_state')), isNull);
      expect(desktopImportStoppedLine(null), isNull);
    });
  });

  test('storageGiB', () {
    expect(storageGiB(_free), '18.5 GB');
    expect(storageGiB(0), '0.0 GB');
  });

  group('phone', () {
    tearDown(NodeStorageWatch.resetForTest);

    test('phoneStorageWarning', () {
      const want = {
        'read_only': '电脑上的移动硬盘变成只读了，备份已暂停，修好后自动继续。',
        'unwritable': '电脑上的移动硬盘写不进去，备份已暂停，修好后自动继续。',
        'missing': '电脑上的移动硬盘未连接，备份已暂停，接上后自动继续。',
        'full': '电脑上的移动硬盘空间已满，备份已暂停，腾出空间后自动继续。',
        'low_space': '电脑上的移动硬盘空间不足，用完后备份会暂停。',
      };
      for (final MapEntry(key: state, value: text) in want.entries) {
        expect(phoneStorageWarning(state), text, reason: state);
      }
      for (final s in ['ok', 'unknown', 'bogus', null]) {
        expect(phoneStorageWarning(s), isNull, reason: '$s');
      }
    });

    test('phoneNodeWarning: a stopped backup first, then the relay, then space',
        () {
      const bad = RelayCertInfo(level: 'bad');
      expect(
        phoneNodeWarning(storageState: 'read_only', relayTlsFailing: true),
        phoneStorageWarning('read_only'),
      );
      expect(
        phoneNodeWarning(
            storageState: 'full', relayTlsFailing: false, relayCert: bad),
        phoneStorageWarning('full'),
      );
      expect(
        phoneNodeWarning(storageState: 'low_space', relayTlsFailing: true),
        relayTlsFailureText,
      );
      expect(
        phoneNodeWarning(
            storageState: 'low_space', relayTlsFailing: false, relayCert: bad),
        relayCertBadText,
      );
      expect(
        phoneNodeWarning(storageState: 'low_space', relayTlsFailing: false),
        phoneStorageWarning('low_space'),
      );
      expect(phoneNodeWarning(relayTlsFailing: false), isNull);
      expect(
        phoneNodeWarning(
            storageState: 'ok',
            relayTlsFailing: false,
            relayCert: const RelayCertInfo(level: 'ok')),
        isNull,
      );
    });

    test('storageStateOfError reads only a node refusing for its drive', () {
      expect(
        storageStateOfError(_refusal(503, {
          'error': 'storage unavailable: backup drive is read-only',
          'code': 'storage_unavailable',
          'state': 'read_only',
        })),
        'read_only',
      );
      expect(storageStateOfError(_refusal(503, {'error': 'busy'})), isNull);
      expect(
          storageStateOfError(_refusal(
              500, {'code': 'storage_unavailable', 'state': 'read_only'})),
          isNull);
      expect(
          storageStateOfError(
              _refusal(503, {'code': 'storage_unavailable', 'state': 3})),
          isNull);
      expect(
          storageStateOfError(_refusal(
              503, '{"code":"storage_unavailable","state":"read_only"}')),
          isNull);
      expect(storageStateOfError(StateError('read_only')), isNull);
      expect(storageStateOfError(null), isNull);
    });

    test('NodeStorageWatch keeps the node\'s latest word', () {
      expect(NodeStorageWatch.state.value, isNull);
      expect(NodeStorageWatch.blocking, isFalse);

      NodeStorageWatch.fromStatus({
        'storage': {'state': 'read_only'},
      });
      expect(NodeStorageWatch.state.value, 'read_only');
      expect(NodeStorageWatch.blocking, isTrue);

      NodeStorageWatch.fromStatus({
        'storage': {'state': 'low_space', 'free_bytes': _free},
      });
      expect(NodeStorageWatch.state.value, 'low_space');
      expect(NodeStorageWatch.blocking, isFalse);

      NodeStorageWatch.refused('full');
      expect(NodeStorageWatch.state.value, 'full');
      expect(NodeStorageWatch.blocking, isTrue);

      // A node that predates the check says nothing about its drive.
      NodeStorageWatch.fromStatus({'disk_free': 1});
      expect(NodeStorageWatch.state.value, isNull);

      NodeStorageWatch.refused('missing');
      NodeStorageWatch.reset();
      expect(NodeStorageWatch.state.value, isNull);
      expect(NodeStorageWatch.blocking, isFalse);
    });

    test('the per-item reason when the node has no room for it', () {
      expect(BackupIssueCode.nodeNoSpace, 'node_no_space');
      expect(
        backupIssueReason(_issue('node_no_space', bytes: 2012560604),
            isVideo: true),
        '未备份：电脑上的移动硬盘空间不足，放不下这段 1.9 GB 视频',
      );
      expect(
        backupIssueReason(_issue('node_no_space', bytes: 5 * 1024 * 1024),
            isVideo: false),
        '未备份：电脑上的移动硬盘空间不足，放不下这张 5.0 MB 照片',
      );
      expect(
        backupIssueReason(_issue('node_no_space'), isVideo: true),
        '未备份：电脑上的移动硬盘空间不足',
      );
    });
  });
}
