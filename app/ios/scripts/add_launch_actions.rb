# Adds Runner/LaunchActions.swift (the 开始录音 widget and icon menu) to the
# Runner target. Safe to run again.
#
#   cd app/ios && ruby scripts/add_launch_actions.rb
require 'xcodeproj'

project = Xcodeproj::Project.open(File.expand_path('../Runner.xcodeproj', __dir__))
runner = project.targets.find { |t| t.name == 'Runner' } or abort 'no Runner target'
group = project.main_group['Runner'] or abort 'no Runner group'

if group.files.any? { |f| f.path == 'LaunchActions.swift' }
  puts 'LaunchActions.swift already in Runner'
else
  runner.add_file_references([group.new_reference('LaunchActions.swift')])
  project.save
  puts 'added LaunchActions.swift to Runner'
end
