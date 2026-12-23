import '../models/photo.dart';
import '../models/timeline_photo.dart';

/// Bursts the node grouped among photos that live only on the node.
///
/// Photos still on the phone are grouped by the phone's own index, which
/// knows about forced backups and what is deletable. The node's grouping
/// covers what was uploaded in full before that existed: those runs collapse
/// into their representative's tile here, and only when the representative
/// is itself in the list — hiding a photo behind nothing is never right.
List<TimelinePhoto> collapseRemoteBursts(List<TimelinePhoto> timeline) {
  final present = <String>{
    for (final p in timeline)
      if (p.serverPhoto != null) p.serverPhoto!.id,
  };
  return [
    for (final p in timeline)
      if (!_isHiddenRemoteExtra(p, present)) p,
  ];
}

bool _isHiddenRemoteExtra(TimelinePhoto p, Set<String> present) {
  if (p.source != PhotoSource.remoteOnly) return false;
  final sp = p.serverPhoto;
  if (sp == null || !sp.isBurstExtra) return false;
  return present.contains(sp.burstRepId);
}

/// Members of the node-side burst [rep] stands for, from the full list of
/// server photos, in capture order.
List<Photo> remoteBurstMembers(Photo rep, List<Photo> serverPhotos) {
  if (!rep.isBurstRepresentative) return const [];
  final members = [
    for (final sp in serverPhotos)
      if (sp.burstRepId == rep.id) sp,
  ]..sort((a, b) => a.displayDate.compareTo(b.displayDate));
  return members;
}
