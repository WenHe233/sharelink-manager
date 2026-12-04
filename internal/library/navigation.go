package library

import "errors"

func (s *Service) DirectoryPath(sourceID, nodeID string) ([]Directory, error) {
	return s.store.DirectoryPath(sourceID, nodeID)
}

func (s *Store) DirectoryPath(sourceID, nodeID string) ([]Directory, error) {
	source, err := s.Source(sourceID)
	if err != nil {
		return nil, errors.New("分享来源不存在")
	}
	root := Directory{ID: source.RootID, Name: source.Name, Path: "/", HasChildren: source.Folders > 0}
	if nodeID == "" || nodeID == source.RootID {
		return []Directory{root}, nil
	}
	path := []Directory{}
	seen := map[string]bool{}
	for nodeID != source.RootID {
		if seen[nodeID] || len(path) > 256 {
			return nil, errors.New("目录层级无效")
		}
		seen[nodeID] = true
		var d Directory
		err = s.readDB().QueryRow("SELECT node_id,name,path,parent_id FROM entries WHERE source_id=? AND node_id=? AND directory=1", sourceID, nodeID).Scan(&d.ID, &d.Name, &d.Path, &d.ParentID)
		if err != nil {
			return nil, errors.New("目录已不存在，请返回来源根目录")
		}
		path = append(path, d)
		nodeID = d.ParentID
	}
	path = append(path, root)
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path, nil
}
