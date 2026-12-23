/// Test data shared by the home zone tests.
library;

/// Asia/Shanghai as the node tabulates it: +08:00, with the 1986-1991
/// summers at +09:00 (two of them here).
final shanghaiConfig = <String, dynamic>{
  'home_time_zone': 'Asia/Shanghai',
  'home_time_zone_offsets': [
    [-2208988800, 28800],
    [515527200, 32400], // 1986-05-03 18:00Z
    [527014800, 28800], // 1986-09-13 17:00Z
    [545162400, 32400], // 1987-04-11 18:00Z
    [558464400, 28800], // 1987-09-12 17:00Z
  ],
};
