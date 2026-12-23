import 'dart:io';

import 'package:photo_manager/photo_manager.dart';
import 'package:rwc_app/services/origin_exporter.dart';

/// Scripted stand-in for photo_manager + the native pre-flight probe.
class FakeExportBackend implements OriginExportBackend {
  bool? local = true;
  OriginResourceInfo? info;

  /// Probe answers consumed one per call before falling back to [info]
  /// (a re-probe after discarding leftover copies sees more free space).
  final List<OriginResourceInfo?> infoQueue = [];

  /// One entry per load call, consumed in order; the last one repeats.
  final List<Future<File?> Function(void Function(double)? onProgress)> script =
      [];

  /// Per-asset steps, used before [script] when the asset has one.
  final Map<String, Future<File?> Function(void Function(double)? onProgress)>
      byId = {};
  final List<PMCancelToken> loads = [];
  final List<String> loadedIds = [];
  final List<PMCancelToken> cancelled = [];
  final List<String> discarded = [];
  int infoCalls = 0;
  int clearCalls = 0;

  @override
  Future<bool?> isLocallyAvailable(AssetEntity asset) async => local;

  @override
  Future<OriginResourceInfo?> resourceInfo(AssetEntity asset) async {
    infoCalls++;
    return infoQueue.isNotEmpty ? infoQueue.removeAt(0) : info;
  }

  @override
  Future<File?> load(
    AssetEntity asset, {
    required PMCancelToken cancelToken,
    void Function(double progress)? onProgress,
  }) {
    final step = byId[asset.id] ??
        script[
            loads.length < script.length ? loads.length : -1 + script.length];
    loads.add(cancelToken);
    loadedIds.add(asset.id);
    return step(onProgress);
  }

  @override
  Future<void> cancel(PMCancelToken token) async => cancelled.add(token);

  @override
  Future<void> clearFileCache() async => clearCalls++;

  @override
  Future<void> discard(File file) async {
    discarded.add(file.path);
    if (await file.exists()) await file.delete();
  }
}
