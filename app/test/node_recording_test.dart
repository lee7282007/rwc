import 'package:flutter_test/flutter_test.dart';
import 'package:rwc_app/desktop/reveal.dart';
import 'package:rwc_app/models/node_recording.dart';

void main() {
  test('parses the node listing', () {
    final list = RecordingList.fromJson({
      'folder': '/Volumes/My Passport/rwc/录音',
      'recordings': [
        {
          'id': 'r1',
          'title': '周会',
          'rel_path': '2026/2026-09-24 1430 周会.m4a',
          'size': 29000000,
          'duration_ms': 3600000,
          'recorded_at': '2026-09-24T06:30:00Z',
          'tz_offset_min': 480,
          'device_id': 'phone-1',
          'created_at': '2026-09-24T07:31:00Z',
          'path': '/Volumes/My Passport/rwc/录音/2026/2026-09-24 1430 周会.m4a',
        }
      ],
    });
    expect(list.folder, '/Volumes/My Passport/rwc/录音');
    final r = list.items.single;
    expect(r.title, '周会');
    expect(r.durationMs, 3600000);
    expect(r.path, endsWith('周会.m4a'));
    expect(r.deviceId, 'phone-1');
    // Shown in the phone's clock, not the Mac's.
    expect(r.recordedAtLocal, DateTime.utc(2026, 9, 24, 14, 30));
  });

  test('an empty listing is fine', () {
    final list = RecordingList.fromJson({'recordings': null});
    expect(list.items, isEmpty);
    expect(list.folder, '');
  });

  test('reveal selects the file in each desktop file manager', () {
    const f = '/data/录音/2026/周会.m4a';
    expectCommand(revealCommand(f, os: 'macos'), 'open', ['-R', f]);
    expectCommand(revealCommand(r'D:\data\录音\周会.m4a', os: 'windows'),
        'explorer', [r'/select,D:\data\录音\周会.m4a']);
    expectCommand(revealCommand(f, os: 'linux'), 'xdg-open', ['/data/录音/2026']);
  });

  test('the reveal action is named for each platform', () {
    expect(revealLabel(os: 'macos'), '在访达中显示');
    expect(revealLabel(os: 'windows'), '在资源管理器中显示');
    expect(revealLabel(os: 'linux'), '打开所在文件夹');
  });

  test('open folder uses the platform opener', () {
    const d = '/data/录音';
    expectCommand(openFolderCommand(d, os: 'macos'), 'open', [d]);
    expectCommand(openFolderCommand(d, os: 'windows'), 'explorer', [d]);
    expectCommand(openFolderCommand(d, os: 'linux'), 'xdg-open', [d]);
  });
}

void expectCommand((String, List<String>) got, String exe, List<String> args) {
  expect(got.$1, exe);
  expect(got.$2, args);
}
