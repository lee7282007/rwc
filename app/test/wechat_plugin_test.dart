import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:rwc_app/desktop/wechat_plugin.dart';

void main() {
  late Directory root;

  setUp(() {
    root = Directory.systemTemp.createTempSync('pb_wechat_plugin');
  });
  tearDown(() => root.deleteSync(recursive: true));

  void manifest(Object doc) => File(p.join(root.path, 'manifest.json'))
      .writeAsStringSync(doc is String ? doc : jsonEncode(doc));

  Map<String, Object> doc({String id = 'wechat', Object? keys}) => {
        'id': id,
        'name': '微信',
        'version': '1.0.0',
        'min_app': '0.2.1',
        'helpers': {'keys': keys ?? 'bin/rwc-wxkey'},
      };

  File helper([String rel = 'bin/rwc-wxkey', bool executable = true]) {
    final f = File(p.join(root.path, rel))..createSync(recursive: true);
    f.writeAsStringSync('#!/bin/sh\nexit 0\n');
    if (executable) Process.runSync('chmod', ['755', f.path]);
    return f;
  }

  test('a well-formed plugin is installed', () async {
    manifest(doc());
    final exe = helper();
    final plugin = await WechatPlugin.detect(root: root.path);
    expect(plugin, isNotNull);
    expect(plugin!.keysHelper, exe.path);
    expect(plugin.version, '1.0.0');
  });

  test('the default root is under Application Support', () {
    expect(WechatPlugin.defaultRoot(home: '/Users/me'),
        '/Users/me/Library/Application Support/RWC/plugins/wechat');
  });

  test('no folder or no manifest: not installed', () async {
    expect(await WechatPlugin.detect(root: p.join(root.path, 'nope')), isNull);
    helper();
    expect(await WechatPlugin.detect(root: root.path), isNull);
  });

  test('a manifest that does not parse: not installed', () async {
    manifest('{"id": "wechat",');
    helper();
    expect(await WechatPlugin.detect(root: root.path), isNull);
    manifest('[1, 2]');
    expect(await WechatPlugin.detect(root: root.path), isNull);
  });

  test('another plugin id: not installed', () async {
    manifest(doc(id: 'wechat2'));
    helper();
    expect(await WechatPlugin.detect(root: root.path), isNull);
  });

  test('no keys helper named: not installed', () async {
    manifest({'id': 'wechat', 'helpers': {}});
    helper();
    expect(await WechatPlugin.detect(root: root.path), isNull);
    manifest({
      'id': 'wechat',
      'helpers': {'keys': 42}
    });
    expect(await WechatPlugin.detect(root: root.path), isNull);
  });

  test('a helper that is missing, a folder, or not executable is refused',
      () async {
    manifest(doc());
    expect(await WechatPlugin.detect(root: root.path), isNull);
    Directory(p.join(root.path, 'bin', 'rwc-wxkey'))
        .createSync(recursive: true);
    expect(await WechatPlugin.detect(root: root.path), isNull);
    Directory(p.join(root.path, 'bin')).deleteSync(recursive: true);
    helper('bin/rwc-wxkey', false);
    expect(await WechatPlugin.detect(root: root.path), isNull);
  });

  test('a helper path that escapes the folder is refused', () async {
    final outside = Directory.systemTemp.createTempSync('pb_outside');
    addTearDown(() => outside.deleteSync(recursive: true));
    final exe = File(p.join(outside.path, 'x'))..writeAsStringSync('#!/bin/sh');
    Process.runSync('chmod', ['755', exe.path]);

    manifest(doc(keys: '../${p.basename(outside.path)}/x'));
    expect(await WechatPlugin.detect(root: root.path), isNull);
    manifest(doc(keys: exe.path)); // absolute
    expect(await WechatPlugin.detect(root: root.path), isNull);
    helper();
    manifest(doc(keys: 'bin/../../${p.basename(root.path)}/bin/rwc-wxkey'));
    expect(await WechatPlugin.detect(root: root.path), isNull);
  });

  test('a symlinked helper, or a symlinked folder on its way, is refused',
      () async {
    final outside = Directory.systemTemp.createTempSync('pb_outside');
    addTearDown(() => outside.deleteSync(recursive: true));
    final exe = File(p.join(outside.path, 'rwc-wxkey'))
      ..writeAsStringSync('#!/bin/sh');
    Process.runSync('chmod', ['755', exe.path]);

    manifest(doc());
    Directory(p.join(root.path, 'bin')).createSync();
    Link(p.join(root.path, 'bin', 'rwc-wxkey')).createSync(exe.path);
    expect(await WechatPlugin.detect(root: root.path), isNull);

    Directory(p.join(root.path, 'bin')).deleteSync(recursive: true);
    Link(p.join(root.path, 'bin')).createSync(outside.path);
    expect(await WechatPlugin.detect(root: root.path), isNull);
  });

  test('a symlinked manifest is refused', () async {
    final outside = Directory.systemTemp.createTempSync('pb_outside');
    addTearDown(() => outside.deleteSync(recursive: true));
    final m = File(p.join(outside.path, 'manifest.json'))
      ..writeAsStringSync(jsonEncode(doc()));
    Link(p.join(root.path, 'manifest.json')).createSync(m.path);
    helper();
    expect(await WechatPlugin.detect(root: root.path), isNull);
  });
}
