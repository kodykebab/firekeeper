# Changelog

A workflow writes this file. [Make a release](docs/releasing.md) explains how.

## v0.7.0

Read the [upgrade guide](https://github.com/kodykebab/firekeeper/blob/main/docs/guide/upgrade.md) before you upgrade from v0.6.0.

### New

- **discovery:** review a compose project before taking it over

### Fixed

- **conversion:** keep writable mounts on their original storage

## v0.6.0

Read the [upgrade guide](https://github.com/kodykebab/firekeeper/blob/main/docs/guide/upgrade.md) before you upgrade from v0.5.0.

### New

- **resources:** compare node capacity and explain placement
- **placement:** choose a strategy and match node labels
- **insights:** explain usage trends and tune memory margins
- **resources:** simulate stack moves before rebalancing
- **resources:** check linked services and backup hosts before a move
- **resources:** review suggestions and apply moves in order
- **resources:** explain host sleep and consolidation opportunities
- **storage:** show device state, mounts and growth forecasts
- **storage:** measure managed volumes and show backup coverage
- **storage:** choose named locations for new managed volumes
- **topology:** explore cluster connections and resource health
- **maintenance:** preview node evacuation and destination overrides
- **maintenance:** verify evacuation before holding a node
- **catalog:** bundle media libraries and personal file apps
- **catalog:** add personal services and monitoring tools
- **catalog:** add development and automation tools
- **catalog:** filter apps and review installation requirements
- **updates:** check compatible public image releases
- **updates:** apply reviewed images through the backup workflow
- **updates:** schedule and cancel reviewed maintenance windows
- **updates:** route release and outcome messages to channels
- **updates:** review multiple stacks and show recent outcomes
- **recovery:** report protection and run isolated drills
- **recovery:** plan host loss and guide alternate restores
- **web:** group navigation and search the cluster by keyboard
- **web:** keep job progress and unread events across pages
- **dashboard:** track active jobs and compare resource use

### Fixed

- **resources:** distinguish busy backups during a volume move
- **resources:** flag missing memory data before suggesting moves
- **storage:** account for rounding in historical capacity readings
- **web:** open the published html guides from the dashboard and search
- **placement:** use live mount capacity when planning a volume move

## v0.5.0

Read the [upgrade guide](https://github.com/kodykebab/firekeeper/blob/main/docs/guide/upgrade.md) before you upgrade from v0.4.0.

### New

- **deploy:** warn about too little memory before a rollback
- **metrics:** let prometheus read the metrics
- **backup:** download single files from a backup
- **web:** open the logs of a broken workload at once
- **web:** group the settings page
- **web:** move idle and discovered out of the menu
- **web:** split the workload and node pages into tabs
- **agent:** keep trying to download an image during an outage
- **deploy:** keep the history and the log of every build
- **apply:** name the variables that a manifest changes
- **env:** change the variables of a workload without its manifest
- **database:** give an app a database with one command
- **deploy:** suggest how to build a new app
- **github:** show the result of each deploy next to its commit
- **deploy:** run a directory of functions as one small container
- **tasks:** call an app or a function at set times
- **cli:** group the commands in the help by topic
- **cli:** show states, progress and questions for a person in a terminal
- **cli:** open a dashboard with fk alone
- **deploy:** test each version before the build
- **deploy:** give the tests of an app empty databases
- **github:** test pull requests without a preview
- **github:** wait for required checks before deploying
- **deploy:** run a command before switching images
- **messages:** filter alerts by severity, category and stack
- **web:** switch between carbon and bonfire
- **setup:** guide installation and check the local host
- **api:** support private reads from enrolled devices
- **web:** guide first deployment and surface failed updates

### Fixed

- **plan:** count the earlier stacks of the same file
- **agent:** remove the helper container of an agent that was killed
- **vm:** keep the network of a new vm after a loss of power
- **web:** put the observe button on the line of its row
- **transport:** keep a stalled reader from cutting off its node
- **sleep:** remember a sleeping host after a restart of the controller
- **events:** follow the activity log also when it is empty
- **log:** log no error when a call ends during its transaction
- **deploy:** keep the paths of an archive inside the app
- **web:** show the reason of a problem in plain words
- **web:** count every state of a stack
- **web:** shorten the digest of an image in the list of a stack
- **web:** keep the page, the labels and the roles in line
- **web:** say that all is well only when every node answered
- **web:** keep the path in a backup on one line and mark a file that is too large
- **messages:** send to the channels that work while another one fails
- **agent:** do not count a pull that the stop of the agent cut off
- **workloads:** allow a forced stop during a removal and a move
- **backup:** report a restore whose content is gone
- **backup:** let the other stacks go on when one is stuck
- **backup:** refuse a snapshot of the controller that is too large
- **agent:** give the refresh of the firewall rules a time limit
- **agent:** delete the secret files of containers that are gone
- **backup:** remove a late copy before the check of a backup
- **import:** read a compose file as compose does
- **vms:** save the storage pool only after its directory exists
- **github:** wait when github limits many calls at once
- **routes:** announce the names again after the network device was replaced
- **images:** confirm an image only after its name is on the disk
- **metrics:** measure the containers while libvirt hangs
- **metrics:** answer prometheus with an error when the workloads cannot be read
- **logs:** end a stream when the agent connected again meanwhile
- **links:** keep a link alive when its port changes
- **cli:** refuse a wrong name in fk node recover --keep
- **cli:** keep the owner of the directory above FIREKEEPER_HOME
- **cli:** stop fk forward while all its connections are in use
- **cli:** let ctrl-c end a question
- **agent:** end a silent build when nobody waits for it
- **agent:** end the freeze of a backup before a new version
- **deploy:** log the error of a function also for a strange address
- **web:** keep sass compatible with carbon and node types on 22
- **github:** finish status writes on shutdown and report reruns as pending
- **deploy:** honor a stop during the final github check
- **controller:** cancel deploy requests before closing agent connections
- **github:** explain token permissions for each feature
- **web:** use the singular for one matching line
- **setup:** install iptables for podman networks on ubuntu

### Faster

- **jobs:** find the jobs of a workload with the index

## v0.4.0

The [notes on GitHub](https://github.com/kodykebab/firekeeper/releases/tag/v0.4.0) describe this version and the versions before it.
